package main

import (
	"log"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	tele "gopkg.in/telebot.v4"
	middleware "gopkg.in/telebot.v4/middleware"
)

// Version is injected at build time via -ldflags "-X main.Version=...".
var Version string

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

	registerHandlers(b)

	log.Printf("Bot started, version %s.", Version)
	b.Start()
}

func getEnv(key, defaultValue string) string {
	value, exists := os.LookupEnv(key)
	if !exists {
		return defaultValue
	}
	return value
}
