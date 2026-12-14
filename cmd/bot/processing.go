package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

var (
	imageProcessingServerURL = getEnv("IMAGE_PROCESSING_SERVER_URL", "http://localhost:8080")
	imageProcessingAPIToken  = getEnv("IMAGE_PROCESSING_API_TOKEN", "")
)

type Stats struct {
	TotalRequests  uint64 `json:"total_requests"`
	TempFilesCount int    `json:"temp_files_count"`
	Version        string `json:"version"`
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
