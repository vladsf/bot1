//! Image processing pipeline: a port of the Go service's
//! convertToBlackAndWhite (grayscale, contrast, sharpen, adaptive
//! thresholding via integral image).

use image::{imageops::FilterType, GenericImageView, GrayImage, Luma};

/// Contrast adjustment percentage, mirroring imaging.AdjustContrast(20).
const CONTRAST: f32 = 20.0;

/// Unsharp-mask amount, mirroring imaging.Sharpen.
const SHARPEN_AMOUNT: f32 = 0.5;

/// Adaptive threshold window radius, mirroring the Go constant s = 21.
const WINDOW_RADIUS: i64 = 21;

/// Toner-saving offset subtracted from the local mean (Go constant c = 15).
const MEAN_OFFSET: i64 = 15;

/// Images with a shorter side below this are upscaled before conversion:
/// interpolation before binarization produces clearer print output than
/// thresholding a low-resolution photo (~A4 width at 300 DPI).
const TARGET_MIN_SIDE: u32 = 2400;

/// Upper bound on the upscale factor so tiny thumbnails don't explode.
const MAX_UPSCALE: f32 = 4.0;

/// Converts an image to printer-friendly black and white:
/// upscale small input -> grayscale -> contrast boost -> sharpen -> adaptive threshold.
pub fn convert_to_black_and_white(img: &image::DynamicImage) -> GrayImage {
    let upscaled = upscale_small(img);
    // Each step's input is dropped as soon as it's consumed so peak memory
    // holds at most two buffers (current + previous).
    let gray = to_grayscale_601(&upscaled);
    let adjusted = {
        let adjusted = adjust_contrast(&gray);
        drop(gray);
        adjusted
    };
    let sharpened = {
        let sharpened = unsharp_mask(&adjusted, SHARPEN_AMOUNT);
        drop(adjusted);
        sharpened
    };
    adaptive_threshold(&sharpened, WINDOW_RADIUS, MEAN_OFFSET)
}

/// Upscales so the shorter side reaches TARGET_MIN_SIDE, capped at
/// MAX_UPSCALE. Larger images pass through untouched.
fn upscale_small(img: &image::DynamicImage) -> image::DynamicImage {
    let (width, height) = img.dimensions();
    let shorter = width.min(height);
    if shorter == 0 || shorter >= TARGET_MIN_SIDE {
        return img.clone();
    }
    let factor = (TARGET_MIN_SIDE as f32 / shorter as f32).min(MAX_UPSCALE);
    let new_w = ((width as f32 * factor).round() as u32).max(1);
    let new_h = ((height as f32 * factor).round() as u32).max(1);
    let resized = img.resize(new_w, new_h, FilterType::CatmullRom);
    eprintln!("Upscaled image from {width}x{height} to {new_w}x{new_h} (factor {factor:.2})");
    resized
}

/// Rec.601 luma, matching golang.org/x/image/draw and imaging.Grayscale
/// (0.299 R + 0.587 G + 0.114 B), rather than the image crate's Rec.709.
fn to_grayscale_601(img: &image::DynamicImage) -> GrayImage {
    let rgba = img.to_rgba8();
    let (width, height) = rgba.dimensions();
    let mut out = GrayImage::new(width, height);
    for (x, y, px) in rgba.enumerate_pixels() {
        let [r, g, b, _] = px.0;
        let luma = 0.299 * r as f32 + 0.587 * g as f32 + 0.114 * b as f32;
        out.put_pixel(x, y, Luma([luma.round().clamp(0.0, 255.0) as u8]));
    }
    out
}

/// Linear contrast stretch around mid-gray: (v - 127.5) * (100 + c) / 100 + 127.5.
fn adjust_contrast(img: &GrayImage) -> GrayImage {
    let factor = (100.0 + CONTRAST) / 100.0;
    let mut out = img.clone();
    for px in out.pixels_mut() {
        let v = px.0[0] as f32;
        px.0[0] = ((v - 127.5) * factor + 127.5).round().clamp(0.0, 255.0) as u8;
    }
    out
}

/// Unsharp mask: out = in + amount * (in - blurred), with a Gaussian blur.
fn unsharp_mask(img: &GrayImage, amount: f32) -> GrayImage {
    if amount <= 0.0 {
        return img.clone();
    }
    let blurred = image::imageops::blur(img, 1.0);
    let mut out = img.clone();
    for (x, y, px) in out.enumerate_pixels_mut() {
        let orig = px.0[0] as f32;
        let blur = blurred.get_pixel(x, y).0[0] as f32;
        px.0[0] = (orig + amount * (orig - blur)).round().clamp(0.0, 255.0) as u8;
    }
    out
}

/// Bradley-style adaptive thresholding with a streaming sliding window, a
/// memory-optimized replacement for the integral-image approach: a pixel
/// darker than its local mean minus the offset becomes black, everything
/// else becomes white.
///
/// Instead of an O(width * height) integral image (~8 bytes/pixel), this
/// keeps only per-column sums for the current row window (O(width)) plus a
/// horizontally sliding row sum, so peak memory stays flat regardless of
/// image size. Produces bit-identical output to the integral version.
fn adaptive_threshold(img: &GrayImage, radius: i64, offset: i64) -> GrayImage {
    let (width, height) = img.dimensions();
    let w = width as i64;
    let h = height as i64;

    // Per-column sums of the pixels inside the current row window
    // [cur_y1, cur_y2].
    let mut col_sums = vec![0i64; w as usize];
    let mut cur_y1: i64 = 0;
    let mut cur_y2: i64 = -1; // empty window

    let add_row = |col_sums: &mut Vec<i64>, y: i64| {
        for x in 0..w {
            col_sums[x as usize] += img.get_pixel(x as u32, y as u32).0[0] as i64;
        }
    };
    let remove_row = |col_sums: &mut Vec<i64>, y: i64| {
        for x in 0..w {
            col_sums[x as usize] -= img.get_pixel(x as u32, y as u32).0[0] as i64;
        }
    };

    let mut out = GrayImage::new(width, height);
    for y in 0..h {
        // Slide the row window to [max(0, y-s), min(h-1, y+s)].
        let wy2 = (y + radius).min(h - 1);
        let wy1 = (y - radius).max(0);
        while cur_y2 < wy2 {
            cur_y2 += 1;
            add_row(&mut col_sums, cur_y2);
        }
        while cur_y1 < wy1 {
            remove_row(&mut col_sums, cur_y1);
            cur_y1 += 1;
        }

        // Horizontally sliding sum over col_sums for columns [x1, x2].
        let mut x1 = (-radius).max(0);
        let mut x2 = radius.min(w - 1);
        let mut sum: i64 = col_sums[x1 as usize..=(x2 as usize)].iter().sum();
        for x in 0..w {
            let count = (x2 - x1 + 1) * (cur_y2 - cur_y1 + 1);
            let local_mean = sum / count;
            let pixel = img.get_pixel(x as u32, y as u32).0[0] as i64;
            let value = if pixel < local_mean - offset { 0 } else { 255 };
            out.put_pixel(x as u32, y as u32, Luma([value as u8]));

            if x + 1 < w {
                let nx1 = (x + 1 - radius).max(0);
                let nx2 = (x + 1 + radius).min(w - 1);
                if nx2 > x2 {
                    sum += col_sums[nx2 as usize];
                }
                if nx1 > x1 {
                    sum -= col_sums[x1 as usize];
                }
                x1 = nx1;
                x2 = nx2;
            }
        }
    }
    out
}

#[cfg(test)]
mod tests {
    use super::*;
    use image::Rgba;

    #[test]
    fn grayscale_uses_rec601() {
        // Pure green: Rec.601 luma = 0.587 * 255 = 149.7 -> 150
        let mut img = image::DynamicImage::new_rgba8(1, 1);
        img.as_mut_rgba8()
            .unwrap()
            .put_pixel(0, 0, Rgba([0, 255, 0, 255]));
        let gray = to_grayscale_601(&img);
        assert_eq!(gray.get_pixel(0, 0).0[0], 150);
    }

    #[test]
    fn contrast_stretches_around_midpoint() {
        let mut img = GrayImage::new(2, 1);
        img.put_pixel(0, 0, Luma([200])); // above midpoint -> brighter
        img.put_pixel(1, 0, Luma([60])); // below midpoint -> darker
        let out = adjust_contrast(&img);
        assert!(out.get_pixel(0, 0).0[0] > 200);
        assert!(out.get_pixel(1, 0).0[0] < 60);
    }

    #[test]
    fn threshold_binarizes_dark_and_light_pixels() {
        // 3x3: center dark (10), rest light (240). With a small radius the
        // center's neighborhood mean is high, so the center goes black.
        let mut img = GrayImage::new(3, 3);
        for y in 0..3 {
            for x in 0..3 {
                let v = if x == 1 && y == 1 { 10 } else { 240 };
                img.put_pixel(x, y, Luma([v]));
            }
        }
        let out = adaptive_threshold(&img, 1, 15);
        assert_eq!(out.get_pixel(1, 1).0[0], 0);
        assert_eq!(out.get_pixel(0, 0).0[0], 255);
        assert_eq!(out.get_pixel(2, 2).0[0], 255);
    }

    #[test]
    fn streaming_threshold_matches_integral_reference() {
        // Reference implementation: the original integral-image version.
        fn integral_threshold(img: &GrayImage, radius: i64, offset: i64) -> GrayImage {
            let (width, height) = img.dimensions();
            let w = width as i64;
            let h = height as i64;
            let mut integral = vec![0i64; ((width + 1) * (height + 1)) as usize];
            for y in 0..h {
                let mut row_sum: i64 = 0;
                for x in 0..w {
                    row_sum += img.get_pixel(x as u32, y as u32).0[0] as i64;
                    let idx = ((y + 1) * (w + 1) + (x + 1)) as usize;
                    integral[idx] = integral[((y) * (w + 1) + (x + 1)) as usize] + row_sum;
                }
            }
            let window_sum = |x1: i64, y1: i64, x2: i64, y2: i64| -> i64 {
                // Inclusive integral image: integral[(y+1)*stride + (x+1)] holds
                // the sum of rows 0..=y, cols 0..=x. Mirrors the Go version's
                // boundary guards (subtract the row/col *before* the window).
                let stride = (w + 1) as usize;
                let mut sum = integral[((y2 + 1) * stride as i64 + x2 + 1) as usize];
                if y1 > 0 {
                    sum -= integral[(y1 * stride as i64 + x2 + 1) as usize];
                }
                if x1 > 0 {
                    sum -= integral[((y2 + 1) * stride as i64 + x1) as usize];
                }
                if y1 > 0 && x1 > 0 {
                    sum += integral[(y1 * stride as i64 + x1) as usize];
                }
                sum
            };
            let mut out = GrayImage::new(width, height);
            for y in 0..h {
                let y1 = (y - radius).max(0);
                let y2 = (y + radius).min(h - 1);
                for x in 0..w {
                    let x1 = (x - radius).max(0);
                    let x2 = (x + radius).min(w - 1);
                    let count = (x2 - x1 + 1) * (y2 - y1 + 1);
                    let local_mean = window_sum(x1, y1, x2, y2) / count;
                    let pixel = img.get_pixel(x as u32, y as u32).0[0] as i64;
                    let value = if pixel < local_mean - offset { 0 } else { 255 };
                    out.put_pixel(x as u32, y as u32, Luma([value as u8]));
                }
            }
            out
        }

        // Deterministic pseudo-random images of odd shapes, including
        // smaller than the window radius, to exercise all boundary paths.
        let mut seed: u64 = 0x12345678;
        let mut next = move || {
            seed = seed
                .wrapping_mul(6364136223846793005)
                .wrapping_add(1442695040888963407);
            (seed >> 33) as u8
        };
        for &(w, h, radius) in &[
            (37u32, 23u32, 5i64),
            (64, 64, 21),
            (5, 5, 21),  // window much larger than image
            (1, 100, 7), // single column
            (100, 1, 7), // single row
            (9, 17, 0),  // degenerate radius
        ] {
            let mut img = GrayImage::new(w, h);
            for y in 0..h {
                for x in 0..w {
                    img.put_pixel(x, y, Luma([next()]));
                }
            }
            let streaming = adaptive_threshold(&img, radius, 15);
            let reference = integral_threshold(&img, radius, 15);
            assert_eq!(streaming, reference, "mismatch at {w}x{h} radius {radius}");
        }
    }

    #[test]
    fn small_images_are_upscaled_to_target() {
        // 589x900 -> shorter side 589 * 4.0 (capped) = 2356
        let img = image::DynamicImage::new_rgba8(589, 900);
        let out = upscale_small(&img);
        assert_eq!(out.width(), 2356);
        assert_eq!(out.height(), 3600);
    }

    #[test]
    fn upscale_stops_at_target_not_factor() {
        // 1000x1000 -> factor 2.4 to reach 2400, under the 4x cap
        let img = image::DynamicImage::new_rgba8(1000, 1000);
        let out = upscale_small(&img);
        assert_eq!(out.width(), 2400);
    }

    #[test]
    fn large_images_pass_through_unchanged() {
        let img = image::DynamicImage::new_rgba8(3000, 4000);
        let out = upscale_small(&img);
        assert_eq!(out.width(), 3000);
        assert_eq!(out.height(), 4000);
    }

    #[test]
    fn full_pipeline_returns_binarized_image() {
        // A half-black/half-white image must come out with both values present.
        let mut img = image::DynamicImage::new_rgba8(4, 2);
        for y in 0..2 {
            for x in 0..4 {
                let v = if x < 2 { 0 } else { 255 };
                img.as_mut_rgba8()
                    .unwrap()
                    .put_pixel(x, y, Rgba([v, v, v, 255]));
            }
        }
        let out = convert_to_black_and_white(&img);
        let values: Vec<u8> = out.pixels().map(|p| p.0[0]).collect();
        assert!(values.contains(&0));
        assert!(values.contains(&255));
    }
}
