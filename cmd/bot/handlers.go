package main

import (
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	tele "gopkg.in/telebot.v4"
)

// registerHandlers wires all bot commands and message handlers.
func registerHandlers(b *tele.Bot) {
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
		serviceVersion := stats.Version
		if serviceVersion == "" {
			serviceVersion = "unknown"
		}
		return c.Send(fmt.Sprintf("Stats: %d reqs, %d files, service %s", stats.TotalRequests, stats.TempFilesCount, serviceVersion))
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
		return sendResult(c, processedImage, "")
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
		return sendResult(c, processedImage, doc.FileName)
	})
}

// sendResult delivers the processed image as a document so Telegram
// doesn't re-compress it, matching the quality of the input path.
func sendResult(c tele.Context, processed io.Reader, originalName string) error {
	var name string
	if originalName == "" {
		name = "photo_" + time.Now().Format("20060102_150405") + ".jpg"
	} else {
		ext := filepath.Ext(originalName)
		name = strings.TrimSuffix(originalName, ext) + "_bw.jpg"
	}
	doc := &tele.Document{
		File:     tele.FromReader(processed),
		FileName: name,
		MIME:     "image/jpeg",
	}
	return c.Send(doc)
}
