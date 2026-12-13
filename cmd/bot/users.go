package main

import (
	"encoding/json"
	"log"
	"os"
	"sync"
	"time"

	tele "gopkg.in/telebot.v4"
)

var (
	Users         sync.Map
	usersFilePath = "users.json"
)

type User struct {
	Username  string    `json:"username"`
	IsBot     bool      `json:"is_bot"`
	CreatedAt time.Time `json:"created_at"`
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

	// Write to a temp file and rename so a crash mid-write can never leave
	// users.json truncated; rename is atomic on Linux.
	file, err := os.CreateTemp(".", "users.json.tmp")
	if err != nil {
		log.Fatalf("Failed to create temporary users file: %v", err)
	}
	tmpPath := file.Name()

	if err := json.NewEncoder(file).Encode(users); err != nil {
		file.Close()
		os.Remove(tmpPath)
		log.Fatalf("Failed to encode users to file: %v", err)
	}
	if err := file.Sync(); err != nil {
		file.Close()
		os.Remove(tmpPath)
		log.Fatalf("Failed to sync users file: %v", err)
	}
	if err := file.Close(); err != nil {
		os.Remove(tmpPath)
		log.Fatalf("Failed to close users file: %v", err)
	}
	if err := os.Rename(tmpPath, usersFilePath); err != nil {
		os.Remove(tmpPath)
		log.Fatalf("Failed to replace users file: %v", err)
	}
	log.Println("Users saved to file.")
}
