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
