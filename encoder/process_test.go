package encoder

import (
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"webp_server_go/config"

	"github.com/davidbyttow/govips/v2/vips"
)

func TestConvertImageStopsAfterPreProcessError(t *testing.T) {
	destination := filepath.Join(t.TempDir(), "oversized.webp")
	err := convertImage(
		filepath.Join("..", "pics", "img_over_16383px.jpg"),
		destination,
		"webp",
		config.ExtraParams{},
	)

	if err == nil || err.Error() != "WebP: image too large" {
		t.Fatalf("expected WebP size error, got %v", err)
	}
	if _, statErr := os.Stat(destination); !os.IsNotExist(statErr) {
		t.Fatalf("expected no output after preprocessing failure, stat error: %v", statErr)
	}
}

func TestResizeImage(t *testing.T) {

	// Define the parameters for the test cases
	testCases := []struct {
		extraParams config.ExtraParams // Extra parameters
		expectedH   int                // Expected height
		expectedW   int                // Expected width
	}{
		// Tests for MaxHeight and MaxWidth
		// Both extraParams.MaxHeight and extraParams.MaxWidth are 0
		{
			extraParams: config.ExtraParams{
				MaxHeight: 0,
				MaxWidth:  0,
			},
			expectedH: 500,
			expectedW: 500,
		},
		// Both extraParams.MaxHeight and extraParams.MaxWidth are greater than 0, but the image size is smaller than the limits
		{
			extraParams: config.ExtraParams{
				MaxHeight: 1000,
				MaxWidth:  1000,
			},
			expectedH: 500,
			expectedW: 500,
		},
		// Both extraParams.MaxHeight and extraParams.MaxWidth are greater than 0, and the image exceeds the limits
		{
			extraParams: config.ExtraParams{
				MaxHeight: 200,
				MaxWidth:  200,
			},
			expectedH: 200,
			expectedW: 200,
		},
		// Only MaxHeight is set to 200
		{
			extraParams: config.ExtraParams{
				MaxHeight: 200,
				MaxWidth:  0,
			},
			expectedH: 200,
			expectedW: 200,
		},

		// Test for Width and Height
		{
			extraParams: config.ExtraParams{
				Width:  200,
				Height: 200,
			},
			expectedW: 200,
			expectedH: 200,
		},
		{
			extraParams: config.ExtraParams{
				Width:  200,
				Height: 500,
			},
			expectedW: 200,
			expectedH: 500,
		},

		// Test for Width and Height larger than original image, should not resize
		{
			extraParams: config.ExtraParams{
				Width:  600,
				Height: 600,
			},
			expectedH: 500,
			expectedW: 500,
		},
	}

	// Iterate through the test cases and perform the tests
	for _, tc := range testCases {
		img, _ := vips.Black(500, 500)
		defer img.Close()
		err := resizeImage(img, tc.extraParams)
		if err != nil {
			t.Errorf("resizeImage failed with error: %v", err)
		}

		// Verify if the adjusted image height and width match the expected values
		actualH := img.Height()
		actualW := img.Width()
		if actualH != tc.expectedH || actualW != tc.expectedW {
			t.Errorf("resizeImage failed: expected (%d, %d), got (%d, %d)", tc.expectedH, tc.expectedW, actualH, actualW)
		}
	}
}

func TestResizeItselfRespectsEnableExtraParams(t *testing.T) {
	oldEnableExtraParams := config.Config.EnableExtraParams
	t.Cleanup(func() {
		config.Config.EnableExtraParams = oldEnableExtraParams
	})

	tmpDir := t.TempDir()
	srcPath := filepath.Join(tmpDir, "source.png")
	srcFile, err := os.Create(srcPath)
	if err != nil {
		t.Fatalf("create source png: %v", err)
	}
	img := image.NewNRGBA(image.Rect(0, 0, 200, 100))
	for y := range 100 {
		for x := range 200 {
			img.Set(x, y, color.NRGBA{R: uint8(x), G: uint8(y), B: 128, A: 255})
		}
	}
	if err := png.Encode(srcFile, img); err != nil {
		_ = srcFile.Close()
		t.Fatalf("encode source png: %v", err)
	}
	if err := srcFile.Close(); err != nil {
		t.Fatalf("close source png: %v", err)
	}

	readDims := func(p string) (int, int) {
		t.Helper()
		f, err := os.Open(p)
		if err != nil {
			t.Fatalf("open %s: %v", p, err)
		}
		defer f.Close()
		cfg, _, err := image.DecodeConfig(f)
		if err != nil {
			t.Fatalf("decode config %s: %v", p, err)
		}
		return cfg.Width, cfg.Height
	}

	config.Config.EnableExtraParams = false
	destDisabled := filepath.Join(tmpDir, "out-disabled")
	ResizeItself(srcPath, destDisabled, config.ExtraParams{Width: 16, Height: 16})
	w, h := readDims(destDisabled)
	if w != 200 || h != 100 {
		t.Fatalf("with EnableExtraParams=false expected 200x100, got %dx%d", w, h)
	}

	config.Config.EnableExtraParams = true
	destEnabled := filepath.Join(tmpDir, "out-enabled")
	ResizeItself(srcPath, destEnabled, config.ExtraParams{Width: 16, Height: 16})
	w, h = readDims(destEnabled)
	if w != 16 || h != 16 {
		t.Fatalf("with EnableExtraParams=true expected 16x16, got %dx%d", w, h)
	}
}
