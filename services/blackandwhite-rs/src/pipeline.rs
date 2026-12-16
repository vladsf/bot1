//! Image processing pipeline: a port of the Go service's
//! convertToBlackAndWhite (grayscale, contrast, sharpen, adaptive
//! thresholding via integral image).

use image::{GrayImage, Luma};

/// Contrast adjustment percentage, mirroring imaging.AdjustContrast(20).
const CONTRAST: f32 = 20.0;

/// Unsharp-mask amount, mirroring imaging.Sharpen.
const SHARPEN_AMOUNT: f32 = 0.5;

/// Adaptive threshold window radius, mirroring the Go constant s = 21.
const WINDOW_RADIUS: i64 = 21;

/// Toner-saving offset subtracted from the local mean (Go constant c = 15).
const MEAN_OFFSET: i64 = 15;

/// Converts an image to printer-friendly black and white:
/// grayscale -> contrast boost -> sharpen -> adaptive threshold.
pub fn convert_to_black_and_white(img: &image::DynamicImage) -> GrayImage {
    let gray = to_grayscale_601(img);
    let adjusted = adjust_contrast(&gray);
    let sharpened = unsharp_mask(&adjusted, SHARPEN_AMOUNT);
    adaptive_threshold(&sharpened, WINDOW_RADIUS, MEAN_OFFSET)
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

/// Bradley-style adaptive thresholding via an integral image, a direct port
/// of the Go implementation: a pixel darker than its local mean minus the
/// offset becomes black, everything else becomes white.
fn adaptive_threshold(img: &GrayImage, radius: i64, offset: i64) -> GrayImage {
    let (width, height) = img.dimensions();
    let w = width as i64;
    let h = height as i64;

    // Integral image with an extra row/column of zeros so window sums
    // need no boundary special cases.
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
        let stride = (w + 1) as usize;
        integral[((y2 + 1) * stride as i64 + x2 + 1) as usize]
            - integral[((y1 + 1) * stride as i64 + x2 + 1) as usize]
            - integral[((y2 + 1) * stride as i64 + x1) as usize]
            + integral[((y1 + 1) * stride as i64 + x1) as usize]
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
