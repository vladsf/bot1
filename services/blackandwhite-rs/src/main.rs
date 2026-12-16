//! HTTP image-processing microservice, a Rust port of the Go blackandwhite
//! service. API and env contract are identical so the Telegram bot works
//! against either implementation.

mod pipeline;

use axum::{
    extract::{DefaultBodyLimit, Multipart, Query, State},
    http::{header, StatusCode},
    middleware::{self, Next},
    response::{IntoResponse, Response},
    routing::{get, post},
    Json, Router,
};
use serde::{Deserialize, Serialize};
use serde_json::json;
use std::sync::{
    atomic::{AtomicU64, Ordering},
    Arc,
};
use tokio::sync::Semaphore;
use std::time::Duration;
use subtle::ConstantTimeEq;

/// Version injected at compile time via the VERSION env var
/// (set in the Dockerfile build stage); falls back to "dev".
const VERSION: &str = match option_env!("VERSION") {
    Some(v) => v,
    None => "dev",
};

/// Largest accepted upload body; the bot only forwards files up to the
/// Telegram Bot API download limit (20 MB), leave headroom.
const MAX_BODY_SIZE: usize = 32 << 20;

/// Simultaneous image-processing tasks; requests beyond this wait in queue.
/// Bounds peak memory to roughly N * (decoded + working buffers).
const MAX_CONCURRENT_PROCESSING: usize = 2;

/// Images above this pixel count are rejected outright.
const MAX_PIXELS: u64 = 24_000_000;

#[derive(Clone)]
struct AppState {
    temp_dir: Arc<String>,
    api_token: Arc<String>,
    request_counter: Arc<AtomicU64>,
    /// Caps concurrent image-processing tasks so a burst of large uploads
    /// queues instead of exhausting memory (OOM under 3+ concurrent 4MB
    /// files is otherwise reachable on small instances).
    processing_permits: Arc<Semaphore>,
}

#[derive(Serialize)]
struct Stats {
    total_requests: u64,
    temp_files_count: usize,
    version: &'static str,
}

#[derive(Deserialize)]
struct ImageQuery {
    id: Option<String>,
}

fn main() {
    let runtime = tokio::runtime::Runtime::new().expect("failed to create tokio runtime");
    runtime.block_on(run());
}

async fn run() {
    let temp_dir = std::env::var("TEMP_DIR").unwrap_or_else(|_| "tmp".to_string());
    let api_token = std::env::var("API_TOKEN").unwrap_or_else(|_| "changeme".to_string());
    std::fs::create_dir_all(&temp_dir).expect("failed to create temporary directory");

    let state = AppState {
        temp_dir: Arc::new(temp_dir.clone()),
        api_token: Arc::new(api_token),
        request_counter: Arc::new(AtomicU64::new(0)),
        processing_permits: Arc::new(Semaphore::new(MAX_CONCURRENT_PROCESSING)),
    };

    tokio::spawn(cleanup_old_files(temp_dir));

    // /image is authenticated; /stats is public, mirroring the Go service.
    let protected = Router::new()
        .route("/image", post(upload_image).get(fetch_image))
        .layer(middleware::from_fn_with_state(
            state.clone(),
            auth_middleware,
        ));
    let app = Router::new()
        .route("/stats", get(stats))
        .merge(protected)
        .layer(DefaultBodyLimit::max(MAX_BODY_SIZE))
        .with_state(state);

    let listener = tokio::net::TcpListener::bind("0.0.0.0:8080")
        .await
        .expect("failed to bind :8080");
    println!("Server listening on :8080, version {VERSION}");
    axum::serve(listener, app).await.expect("server error");
}

/// Bearer-token check with a constant-time comparison so response timing
/// doesn't leak how many leading bytes of the token were guessed correctly.
async fn auth_middleware(
    State(state): State<AppState>,
    req: axum::extract::Request,
    next: Next,
) -> Response {
    let token = req
        .headers()
        .get(header::AUTHORIZATION)
        .and_then(|v| v.to_str().ok())
        .unwrap_or("");
    let expected = format!("Bearer {}", state.api_token);
    if token.as_bytes().ct_eq(expected.as_bytes()).unwrap_u8() != 1 {
        return (StatusCode::UNAUTHORIZED, "Unauthorized").into_response();
    }
    state.request_counter.fetch_add(1, Ordering::Relaxed);
    next.run(req).await
}

async fn upload_image(State(state): State<AppState>, mut multipart: Multipart) -> Response {
    // Take the first field named "file", like Go's r.FormFile("file").
    let mut file_bytes: Option<Vec<u8>> = None;
    while let Ok(Some(field)) = multipart.next_field().await {
        if field.name() == Some("file") {
            match field.bytes().await {
                Ok(bytes) => {
                    file_bytes = Some(bytes.to_vec());
                    break;
                }
                Err(_) => {
                    return (StatusCode::BAD_REQUEST, "Failed to retrieve file").into_response()
                }
            }
        }
    }
    let Some(bytes) = file_bytes else {
        return (
            StatusCode::BAD_REQUEST,
            "Failed to parse multipart form",
        )
            .into_response();
    };

    let id = uuid::Uuid::new_v4().to_string();
    let temp_dir = state.temp_dir.clone();

    // Queue instead of piling up memory when many large images arrive at once.
    let permit = state
        .processing_permits
        .clone()
        .acquire_owned()
        .await
        .expect("semaphore closed");

    // CPU-bound work must leave the async runtime, like Go does implicitly.
    let id_for_task = id.clone();
    let result = tokio::task::spawn_blocking(move || -> Result<(), PipelineError> {
        let img = image::load_from_memory(&bytes)?;
        let (w, h) = (img.width() as u64, img.height() as u64);
        if w * h > MAX_PIXELS {
            return Err(PipelineError::TooLarge);
        }
        let bw = pipeline::convert_to_black_and_white(&img);
        drop(img);
        let path = std::path::Path::new(&*temp_dir).join(format!("{id_for_task}.jpg"));
        let file = std::fs::File::create(path)?;
        // Quality 75 matches Go's jpeg.Encode default.
        bw.write_with_encoder(image::codecs::jpeg::JpegEncoder::new_with_quality(
            file, 75,
        ))?;
        Ok(())
    })
    .await;

    drop(permit);

    match result {
        Ok(Ok(())) => Json(json!({ "id": id })).into_response(),
        Ok(Err(PipelineError::TooLarge)) => {
            (StatusCode::PAYLOAD_TOO_LARGE, "Image is too large").into_response()
        }
        Ok(Err(PipelineError::Image(e))) => {
            eprintln!("Failed to convert image: {e}");
            (StatusCode::INTERNAL_SERVER_ERROR, "Failed to convert image").into_response()
        }
        Ok(Err(PipelineError::Io(e))) => {
            eprintln!("Failed to store image: {e}");
            (StatusCode::INTERNAL_SERVER_ERROR, "Failed to convert image").into_response()
        }
        Err(e) => {
            eprintln!("Processing task panicked: {e}");
            (StatusCode::INTERNAL_SERVER_ERROR, "Failed to convert image").into_response()
        }
    }
}

/// Errors surfaced from the blocking pipeline task.
#[derive(Debug)]
enum PipelineError {
    TooLarge,
    Image(image::ImageError),
    Io(std::io::Error),
}

impl From<image::ImageError> for PipelineError {
    fn from(e: image::ImageError) -> Self {
        PipelineError::Image(e)
    }
}

impl From<std::io::Error> for PipelineError {
    fn from(e: std::io::Error) -> Self {
        PipelineError::Io(e)
    }
}

async fn fetch_image(State(state): State<AppState>, Query(q): Query<ImageQuery>) -> Response {
    // Sanitize to hex + dashes, mirroring sanitizeUUIDQueryParam.
    let id = q
        .id
        .unwrap_or_default()
        .chars()
        .filter(|c| c.is_ascii_hexdigit() || *c == '-')
        .collect::<String>();
    let path = std::path::Path::new(&*state.temp_dir).join(format!("{id}.jpg"));

    // Decode and re-encode, mirroring the Go handler's behavior.
    let result = tokio::task::spawn_blocking(move || -> Result<Vec<u8>, image::ImageError> {
        let img = image::open(path)?;
        let mut out = Vec::new();
        img.write_with_encoder(image::codecs::jpeg::JpegEncoder::new_with_quality(
            &mut out, 75,
        ))?;
        Ok(out)
    })
    .await;

    match result {
        Ok(Ok(bytes)) => (
            [(header::CONTENT_TYPE, "image/jpeg")],
            bytes,
        )
            .into_response(),
        Ok(Err(image::ImageError::IoError(e)))
            if e.kind() == std::io::ErrorKind::NotFound =>
        {
            (StatusCode::NOT_FOUND, "Image not found").into_response()
        }
        _ => (StatusCode::INTERNAL_SERVER_ERROR, "Failed to decode image").into_response(),
    }
}

async fn stats(State(state): State<AppState>) -> Response {
    let temp_files_count = std::fs::read_dir(&*state.temp_dir)
        .map(|entries| entries.count())
        .unwrap_or(0);
    Json(Stats {
        total_requests: state.request_counter.load(Ordering::Relaxed),
        temp_files_count,
        version: VERSION,
    })
    .into_response()
}

/// Hourly sweep removing files older than 24 hours, mirroring the Go
/// cleanup goroutine.
async fn cleanup_old_files(temp_dir: String) {
    loop {
        tokio::time::sleep(Duration::from_secs(3600)).await;
        let dir = temp_dir.clone();
        tokio::task::spawn_blocking(move || {
            let Ok(entries) = std::fs::read_dir(&dir) else {
                eprintln!("Failed to read temp directory: {dir}");
                return;
            };
            let cutoff = std::time::SystemTime::now() - Duration::from_secs(24 * 3600);
            for entry in entries.flatten() {
                let Ok(meta) = entry.metadata() else { continue };
                let Ok(modified) = meta.modified() else { continue };
                if modified < cutoff {
                    match std::fs::remove_file(entry.path()) {
                        Ok(()) => println!("Removed old file: {}", entry.path().display()),
                        Err(e) => eprintln!("Failed to remove old file: {e}"),
                    }
                }
            }
        })
        .await
        .ok();
    }
}
