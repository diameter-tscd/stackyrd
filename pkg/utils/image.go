package utils

import (
	"fmt"
	"image"
	"path/filepath"
	"strings"

	// Register standard decoders for image.Decode (used by thumbnailing).
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"

	"golang.org/x/image/draw"

	// bmp/tiff/webp decoders for image.Decode
	_ "golang.org/x/image/bmp"
	_ "golang.org/x/image/tiff"
	_ "golang.org/x/image/webp"
)

// ImageFormat represents supported image formats
type ImageFormat string

const (
	FormatJPEG ImageFormat = "jpeg"
	FormatPNG  ImageFormat = "png"
	FormatGIF  ImageFormat = "gif"
	FormatBMP  ImageFormat = "bmp"
	FormatTIFF ImageFormat = "tiff"
	FormatWebP ImageFormat = "webp"
)

// DetectImageFormat detects image format from file extension
func DetectImageFormat(path string) (ImageFormat, error) {
	ext := strings.ToLower(filepath.Ext(path))
	switch ext {
	case ".jpg", ".jpeg":
		return FormatJPEG, nil
	case ".png":
		return FormatPNG, nil
	case ".gif":
		return FormatGIF, nil
	case ".bmp":
		return FormatBMP, nil
	case ".tif", ".tiff":
		return FormatTIFF, nil
	case ".webp":
		return FormatWebP, nil
	default:
		return "", fmt.Errorf("unsupported file extension: %s", ext)
	}
}

// Cropspec defines a crop rectangle
type Cropspec struct {
	X, Y          int // top-left origin
	Width, Height int // crop dimensions (0 = use image bounds)
}

// Crop cuts a rectangular region from the image.
func Crop(img image.Image, spec Cropspec) image.Image {
	bounds := img.Bounds()
	srcW := bounds.Dx()
	srcH := bounds.Dy()

	x := clamp(spec.X, 0, srcW-1)
	y := clamp(spec.Y, 0, srcH-1)
	w := spec.Width
	if w <= 0 || w > srcW-x {
		w = srcW - x
	}
	h := spec.Height
	if h <= 0 || h > srcH-y {
		h = srcH - y
	}

	cropped := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(cropped, cropped.Bounds(), img, image.Pt(x, y), draw.Src)
	return cropped
}

// CenterCrop crops the image to the largest centered square, then
// optionally resizes to the target dimensions.
func CenterCrop(img image.Image, targetWidth, targetHeight uint) image.Image {
	bounds := img.Bounds()
	w := bounds.Dx()
	h := bounds.Dy()

	var size int
	var x, y int
	if w < h {
		size = w
		x = 0
		y = (h - size) / 2
	} else {
		size = h
		x = (w - size) / 2
		y = 0
	}

	cropped := Crop(img, Cropspec{X: x, Y: y, Width: size, Height: size})

	if targetWidth > 0 || targetHeight > 0 {
		if targetWidth == 0 {
			targetWidth = targetHeight
		}
		if targetHeight == 0 {
			targetHeight = targetWidth
		}
		return scaleImage(cropped, targetWidth, targetHeight)
	}

	return cropped
}

// Thumbnail generates a square thumbnail by center-cropping and resizing.
func Thumbnail(img image.Image, size uint) image.Image {
	return CenterCrop(img, size, size)
}

// scaleImage resizes src to the target dimensions using high-quality Catmull-Rom
// interpolation (replaces the abandoned nfnt/resize package).
func scaleImage(src image.Image, width, height uint) image.Image {
	dst := image.NewRGBA(image.Rect(0, 0, int(width), int(height)))
	draw.CatmullRom.Scale(dst, dst.Bounds(), src, src.Bounds(), draw.Over, nil)
	return dst
}

func clamp(val, minVal, maxVal int) int {
	return max(minVal, min(val, maxVal))
}
