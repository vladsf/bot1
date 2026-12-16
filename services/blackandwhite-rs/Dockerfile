# Build the binary
FROM rust:1-slim AS builder

WORKDIR /build

# Cache dependencies separately from source
COPY Cargo.toml Cargo.lock ./
COPY src ./src

# Stamp the binary with the version at compile time
ARG VERSION=dev
ENV VERSION=${VERSION}
RUN cargo build --release

# Start from a minimal runtime image
FROM gcr.io/distroless/cc-debian12

COPY --from=builder /build/target/release/blackandwhite_rs /usr/local/bin/blackandwhite_rs

WORKDIR /app

EXPOSE 8080

ENTRYPOINT ["blackandwhite_rs"]
