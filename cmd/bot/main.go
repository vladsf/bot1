package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"mime/multipart"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	tele "gopkg.in/telebot.v4"
	middleware "gopkg.in/telebot.v4/middleware"
)

var (
	Version string
	Users   sync.Map
)

type Stats struct {
	TotalRequests  uint64 `json:"total_requests"`
	TempFilesCount int    `json:"temp_files_count"`
}

type User struct {
	Username  string    `json:"username"`
	IsBot     bool      `json:"is_bot"`
	CreatedAt time.Time `json:"created_at"`
}

var (
	imageProcessingServerURL = getEnv("IMAGE_PROCESSING_SERVER_URL", "http://localhost:8080")
	imageProcessingAPIToken  = getEnv("IMAGE_PROCESSING_API_TOKEN", "")
	usersFilePath            = "users.json"
)

// adminIDs gates the /annc broadcast command; empty means /annc is disabled.
var adminIDs = parseAdminIDs(getEnv("TG_ADMIN_IDS", ""))

func parseAdminIDs(raw string) map[int64]bool {
	ids := make(map[int64]bool)
	for _, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if id, err := strconv.ParseInt(part, 10, 64); err == nil {
			ids[id] = true
		} else {
			log.Printf("Ignoring invalid admin ID %q in TG_ADMIN_IDS: %v", part, err)
		}
	}
	return ids
}

func main() {
	loadUsers()

	// Create a channel to receive signals
	sigChan := make(chan os.Signal, 1)
	// Handle both SIGTERM (systemd/docker stop) and SIGINT (Ctrl+C) so users.json is saved
	signal.Notify(sigChan, syscall.SIGTERM, syscall.SIGINT)

	// Start a goroutine to handle the signal
	go func() {
		<-sigChan
		saveUsers()
		os.Exit(0)
	}()

	pref := tele.Settings{
		Token:  os.Getenv("TG_BOT_TOKEN"),
		Poller: &tele.LongPoller{Timeout: 10 * time.Second},
	}

	b, err := tele.NewBot(pref)
	if err != nil {
		log.Fatal(err)
		return
	}

	if enableLogger := os.Getenv("TG_ENABLE_LOGGER"); enableLogger != "" {
		b.Use(middleware.Logger())
	}

	b.Handle("/hello", func(c tele.Context) error {
		user := c.Sender()
		if user != nil {
			welcomeMessage := fmt.Sprintf("Hello, %s! I can gray scale your photos!", user.FirstName)
			return c.Send(welcomeMessage)
		} else {
			return c.Send("Hello, I can gray scale your photos!")
		}
	})

	b.Handle("/help", func(c tele.Context) error {
		return c.Send("Upload your photo and we'll gray scale it for you! For the best quality, send the image as a file (attachment), not as a photo — Telegram compresses photos but delivers files as-is.")
	})

	b.Handle("/settings", func(c tele.Context) error {
		return c.Send("Settings not implemented yet!")
	})

	b.Handle("/start", func(c tele.Context) error {
		user := c.Sender()
		if user != nil {
			welcomeMessage := fmt.Sprintf("Welcome, %s!", user.FirstName)
			storeUser(user)
			return c.Send(welcomeMessage)
		} else {
			return c.Send("Welcome!")
		}
	})

	b.Handle("/stats", func(c tele.Context) error {
		stats, err := getStats()
		if err != nil {
			return c.Send("Failed to retrieve stats: " + err.Error())
		}
		return c.Send(fmt.Sprintf("Stats: %d reqs, %d files", stats.TotalRequests, stats.TempFilesCount))
	})

	b.Handle("/annc", func(c tele.Context) error {
		sender := c.Sender()
		if sender == nil || !adminIDs[sender.ID] {
			// Silently ignore non-admins so the command's existence isn't advertised
			return nil
		}
		message := c.Message().Payload
		if message == "" {
			return c.Send("Please provide a message for the announcement.")
		}
		Users.Range(func(key, value interface{}) bool {
			id, _ := key.(int64)
			user, _ := value.(User)
			recipient := &tele.User{ID: id, Username: user.Username, FirstName: user.Username, IsBot: user.IsBot}
			if _, err := b.Send(recipient, message); err != nil {
				var teleErr *tele.Error
				if errors.As(err, &teleErr) && teleErr.Code == http.StatusForbidden {
					// 403 means the user is deactivated or blocked the bot; the
					// error is permanent, so stop keeping them in the registry.
					Users.Delete(id)
					log.Printf("Removed deactivated/blocked user %d from the registry", id)
					return true
				}
				log.Printf("Failed to send announcement to user %d: %v", id, err)
				// Consider adding retry logic or other error handling here
			}
			time.Sleep(time.Millisecond * 100) // Add a delay to avoid rate limiting
			return true
		})
		saveUsers()
		return c.Send("Announcement sent to all users!")
	})

	b.Handle(tele.OnText, func(c tele.Context) error {
		// Handle all text messages that are not commands here, if needed.
		// If you don't need special handling, you can leave it empty or just have a default response.
		return c.Send("You said: " + c.Text())
	})

	b.Handle(tele.OnPhoto, func(c tele.Context) error {
		photo := c.Message().Photo
		file := &tele.File{FileID: photo.FileID}

		// Create a temporary file to save the downloaded photo
		tempFilePath := filepath.Join(os.TempDir(), photo.FileID+".jpg")
		if err := b.Download(file, tempFilePath); err != nil {
			return c.Send("Failed to download photo.")
		}
		defer os.Remove(tempFilePath)

		// Inform the user that their photo is being processed
		if err := c.Send("Your photo is being processed. Please wait..."); err != nil {
			return err
		}

		// Send the photo to the image processing server
		processedImage, err := processImage(tempFilePath)
		if err != nil {
			return c.Send("Failed to process image: " + err.Error())
		}

		// Send the processed image back to the user
		return c.Send(&tele.Photo{File: tele.FromReader(processedImage)})
	})

	// Documents sent as files are delivered by Telegram without compression,
	// unlike photos which are rescaled and re-encoded by the client.
	const maxFileSize = 20 << 20 // 20 MB, Telegram Bot API download limit
	b.Handle(tele.OnDocument, func(c tele.Context) error {
		doc := c.Message().Document
		if doc == nil {
			return nil
		}
		if !strings.HasPrefix(doc.MIME, "image/") {
			return c.Send("Please send an image file (for example, .jpg or .png).")
		}
		if doc.FileSize > maxFileSize {
			return c.Send("File is too large. Telegram bots can only download files up to 20 MB.")
		}

		// Prefix with a timestamp so concurrent uploads with the same file name don't collide
		fileName := fmt.Sprintf("%d_%s", time.Now().UnixNano(), doc.FileName)
		tempFilePath := filepath.Join(os.TempDir(), fileName)
		if err := b.Download(doc.MediaFile(), tempFilePath); err != nil {
			return c.Send("Failed to download file.")
		}
		defer os.Remove(tempFilePath)

		// Inform the user that their file is being processed
		if err := c.Send("Your image is being processed. Please wait..."); err != nil {
			return err
		}

		// Send the file to the image processing server
		processedImage, err := processImage(tempFilePath)
		if err != nil {
			return c.Send("Failed to process image: " + err.Error())
		}

		// Send the processed image back to the user
		return c.Send(&tele.Photo{File: tele.FromReader(processedImage)})
	})

	log.Printf("Bot started, version %s.", Version)
	b.Start()
}

func storeUser(user *tele.User) {
	if _, exists := Users.Load(user.ID); !exists {
		newUser := User{
			Username:  user.Username,
			IsBot:     user.IsBot,
			CreatedAt: time.Now(),
		}
		Users.Store(user.ID, newUser)
	}
}

func loadUsers() {
	file, err := os.Open(usersFilePath)
	if err != nil {
		if os.IsNotExist(err) {
			return
		}
		log.Fatalf("Failed to open users file: %v", err)
	}
	defer file.Close()

	decoder := json.NewDecoder(file)
	users := make(map[int64]User)
	if err := decoder.Decode(&users); err != nil {
		log.Fatalf("Failed to decode users file: %v", err)
	}

	for id, user := range users {
		Users.Store(id, user)
	}
	log.Println("Users loaded from file.")
}

func saveUsers() {
	file, err := os.Create(usersFilePath)
	if err != nil {
		log.Fatalf("Failed to create users file: %v", err)
	}
	defer file.Close()

	users := make(map[int64]User)
	Users.Range(func(key, value interface{}) bool {
		id, ok := key.(int64)
		if !ok {
			return false
		}
		user, ok := value.(User)
		if !ok {
			return false
		}
		users[id] = user
		return true
	})

	encoder := json.NewEncoder(file)
	if err := encoder.Encode(users); err != nil {
		log.Fatalf("Failed to encode users to file: %v", err)
	}
	log.Println("Users saved to file.")
}

// apiClient is shared by all calls to the image-processing service; the
// default http.Client has no timeout and could hang a handler forever.
var apiClient = &http.Client{Timeout: 30 * time.Second}

func getStats() (Stats, error) {
	resp, err := apiClient.Get(fmt.Sprintf("%s/stats", imageProcessingServerURL))
	result := Stats{}
	if err != nil {
		return result, fmt.Errorf("failed to send request: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return result, fmt.Errorf("server returned non-200 status: %v", resp.Status)
	}

	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return result, fmt.Errorf("failed to decode response: %v", err)
	}

	return result, nil
}

func processImage(filePath string) (io.Reader, error) {
	file, err := os.Open(filePath)
	if err != nil {
		return nil, fmt.Errorf("failed to open file: %v", err)
	}
	defer file.Close()

	// Create a buffer to store the multipart form data
	body := &bytes.Buffer{}
	writer := multipart.NewWriter(body)

	// Create a form field for the file
	part, err := writer.CreateFormFile("file", filepath.Base(filePath))
	if err != nil {
		return nil, fmt.Errorf("failed to create form file: %v", err)
	}

	// Copy the file content to the form field
	if _, err := io.Copy(part, file); err != nil {
		return nil, fmt.Errorf("failed to copy file content: %v", err)
	}

	// Close the writer to finalize the form
	if err := writer.Close(); err != nil {
		return nil, fmt.Errorf("failed to close writer: %v", err)
	}

	// Capture the bytes so we can replay them
	bodyBytes := body.Bytes()
	headers := map[string]string{
		"Content-Type": writer.FormDataContentType(),
	}
	if imageProcessingAPIToken != "" {
		headers["Authorization"] = "Bearer " + imageProcessingAPIToken
	}

	client := apiClient

	// Submit image for processing
	resp, err := doWithRetry(client, "POST", imageProcessingServerURL+"/image", headers, func() io.ReadCloser {
		return io.NopCloser(bytes.NewReader(bodyBytes))
	})
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	// Parse the response to get the image ID
	var result struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return nil, fmt.Errorf("failed to decode response: %v", err)
	}

	// Wait for 1 second before requesting the processed image
	time.Sleep(1 * time.Second)

	// Request the processed image using the image ID
	imageURL := fmt.Sprintf("%s/image?id=%s", imageProcessingServerURL, result.ID)

	// We pass nil for bodyProvider because GET doesn't need a body
	resp, err = doWithRetry(client, "GET", imageURL, headers, nil)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("server returned non-200 status: %v", resp.Status)
	}
	defer resp.Body.Close()

	// Read the response body into a buffer
	var buf bytes.Buffer
	if _, err := io.Copy(&buf, resp.Body); err != nil {
		return nil, fmt.Errorf("failed to read response body: %v", err)
	}

	return &buf, nil
}

func getEnv(key, defaultValue string) string {
	value, exists := os.LookupEnv(key)
	if !exists {
		return defaultValue
	}
	return value
}

// bodyProvider allows us to create a fresh reader for every retry attempt
type bodyProvider func() io.ReadCloser

func doWithRetry(client *http.Client, method, url string, headers map[string]string, getBody bodyProvider) (*http.Response, error) {
	var resp *http.Response
	var err error

	maxRetries := 5
	initialBackoff := 500 * time.Millisecond

	for i := 0; i < maxRetries; i++ {
		var body io.ReadCloser
		if getBody != nil {
			body = getBody()
		}

		req, err := http.NewRequest(method, url, body)
		if err != nil {
			return nil, err
		}

		for k, v := range headers {
			req.Header.Set(k, v)
		}

		resp, err = client.Do(req)

		// Retry if: network error OR server-side error (5xx)
		if err == nil && resp.StatusCode < 500 && resp.StatusCode != http.StatusNotFound {
			return resp, nil
		}

		if resp != nil {
			resp.Body.Close()
		}

		if i < maxRetries-1 {
			time.Sleep(initialBackoff * (1 << i))
		}
	}

	if err != nil {
		return nil, fmt.Errorf("after %d attempts: %w", maxRetries, err)
	}
	return nil, fmt.Errorf("after %d attempts: server returned %s", maxRetries, resp.Status)
}
