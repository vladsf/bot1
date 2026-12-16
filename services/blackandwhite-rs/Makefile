# Makefile for building and pushing the Rust blackandwhite Docker image

# Define the image name and version
IMAGE_NAME := blackandwhite-rs
IMAGE_VERSION := latest

# Define the Docker repository
DOCKER_REPO := vladsf

# Define the full image tag
IMAGE_TAG := $(DOCKER_REPO)/$(IMAGE_NAME):$(IMAGE_VERSION)

# Version stamped into the binary via the VERSION build arg
VERSION := $(shell git describe --tags --always 2>/dev/null || echo dev)

# Default target
all: build push

# Build the Docker image
build:
	docker build --build-arg VERSION=$(VERSION) -t $(IMAGE_TAG) .

# Push the Docker image to the repository
push:
	docker push $(IMAGE_TAG)

# Clean up
clean:
	-docker rmi $(IMAGE_TAG)

# Run unit tests
test:
	cargo test

# Run linter
clippy:
	cargo clippy

.PHONY: all build push clean test clippy
