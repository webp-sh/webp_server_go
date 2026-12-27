package handler

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
	"webp_server_go/config"
	"webp_server_go/helper"

	"github.com/gofiber/fiber/v2"
	"github.com/patrickmn/go-cache"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func setupIsolatedExtraParamsTest(t *testing.T, enableExtraParams bool) (string, string, string) {
	t.Helper()

	oldCfg := *config.Config
	oldMap := config.Config.ImageMap
	oldAllowed := append([]string(nil), config.Config.AllowedTypes...)
	oldAllowAll := config.AllowAllExtensions
	oldRemoteCache := config.RemoteCache
	t.Cleanup(func() {
		*config.Config = oldCfg
		config.Config.ImageMap = oldMap
		config.Config.AllowedTypes = oldAllowed
		config.AllowAllExtensions = oldAllowAll
		config.RemoteCache = oldRemoteCache
	})

	tmpDir := t.TempDir()
	imgDir := filepath.Join(tmpDir, "pics")
	exhaustDir := filepath.Join(tmpDir, "exhaust")
	metaDir := filepath.Join(tmpDir, "metadata")
	remoteRawDir := filepath.Join(tmpDir, "remote-raw")
	require.NoError(t, os.MkdirAll(imgDir, 0o755))

	writeGeneratedJPEG(t, filepath.Join(imgDir, "sample.jpg"), 200, 150)
	writeGeneratedPNG(t, filepath.Join(imgDir, "sample.png"), 200, 150)

	config.Config.ImgPath = imgDir
	config.Config.ExhaustPath = exhaustDir
	config.Config.MetadataPath = metaDir
	config.Config.RemoteRawPath = remoteRawDir
	config.Config.AllowedTypes = []string{"jpg", "png", "jpeg"}
	config.Config.EnableWebP = true
	config.Config.EnableAVIF = false
	config.Config.EnableJXL = false
	config.Config.EnableExtraParams = enableExtraParams
	config.Config.Quality = 80
	config.Config.ImageMap = map[string]string{}
	config.AllowAllExtensions = false
	config.RemoteCache = cache.New(cache.NoExpiration, 10*time.Minute)

	return imgDir, exhaustDir, metaDir
}

func makeTestImage(w, h int) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.Set(x, y, color.NRGBA{
				R: uint8((x * 13) & 0xff),
				G: uint8((y * 17) & 0xff),
				B: uint8(((x + y) * 7) & 0xff),
				A: 255,
			})
		}
	}
	return img
}

func writeGeneratedJPEG(t *testing.T, dest string, w, h int) {
	t.Helper()
	f, err := os.Create(dest)
	require.NoError(t, err)
	require.NoError(t, jpeg.Encode(f, makeTestImage(w, h), &jpeg.Options{Quality: 85}))
	require.NoError(t, f.Close())
}

func writeGeneratedPNG(t *testing.T, dest string, w, h int) {
	t.Helper()
	f, err := os.Create(dest)
	require.NoError(t, err)
	require.NoError(t, png.Encode(f, makeTestImage(w, h)))
	require.NoError(t, f.Close())
}

func decodeImageDims(t *testing.T, data []byte) (int, int) {
	t.Helper()
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	require.NoError(t, err)
	return cfg.Width, cfg.Height
}

func TestExtraParamsDisabledBlocksResizeAndCacheGrowth(t *testing.T) {
	_, exhaustDir, metaDir := setupIsolatedExtraParamsTest(t, false)
	app := fiber.New()
	app.Get("/*", Convert)

	// Legacy Accept: */* path must not resize when ENABLE_EXTRA_PARAMS=false.
	respOrig, dataOrig := requestRawPathToServer("/sample.jpg", "127.0.0.1:3333", app, curlUA, "*/*")
	require.NotNil(t, respOrig)
	defer respOrig.Body.Close()
	assert.Equal(t, http.StatusOK, respOrig.StatusCode)
	w, h := decodeImageDims(t, dataOrig)
	assert.Equal(t, 200, w)
	assert.Equal(t, 150, h)

	respResized, dataResized := requestRawPathToServer("/sample.jpg?width=16&height=16", "127.0.0.1:3333", app, curlUA, "*/*")
	require.NotNil(t, respResized)
	defer respResized.Body.Close()
	assert.Equal(t, http.StatusOK, respResized.StatusCode)
	w, h = decodeImageDims(t, dataResized)
	assert.Equal(t, 200, w)
	assert.Equal(t, 150, h)

	// Warm WebP path as well, then ensure varying resize params create 0 new cache or metadata files.
	respWarm, _ := requestRawPathToServer("/sample.png", "127.0.0.1:3333", app, chromeUA, acceptWebP)
	require.NotNil(t, respWarm)
	respWarm.Body.Close()
	assert.Equal(t, http.StatusOK, respWarm.StatusCode)

	baseExhaust := helper.FileCount(exhaustDir)
	baseMeta := helper.FileCount(metaDir)

	for i := 1; i <= 20; i++ {
		r1, _ := requestRawPathToServer(fmt.Sprintf("/sample.png?width=%d", i), "127.0.0.1:3333", app, chromeUA, acceptWebP)
		require.NotNil(t, r1)
		r1.Body.Close()
		assert.Equal(t, http.StatusOK, r1.StatusCode)

		r2, _ := requestRawPathToServer(fmt.Sprintf("/sample.jpg?width=%d", i), "127.0.0.1:3333", app, curlUA, "*/*")
		require.NotNil(t, r2)
		r2.Body.Close()
		assert.Equal(t, http.StatusOK, r2.StatusCode)
	}

	for _, rawPath := range []string{"/sample.png?width=abc&height=-5", "/sample.jpg?width=abc&height=-5"} {
		accept := acceptWebP
		if rawPath == "/sample.jpg?width=abc&height=-5" {
			accept = "*/*"
		}
		r, _ := requestRawPathToServer(rawPath, "127.0.0.1:3333", app, chromeUA, accept)
		require.NotNil(t, r)
		r.Body.Close()
		assert.Equal(t, http.StatusOK, r.StatusCode)
	}

	assert.Equal(t, baseExhaust, helper.FileCount(exhaustDir))
	assert.Equal(t, baseMeta, helper.FileCount(metaDir))

	// Cold-cache concurrent bursts with distinct width params collapse to 1 metadata and 1 exhaust file.
	for _, tc := range []struct {
		name   string
		path   string
		accept string
	}{
		{name: "webp", path: "/sample.png", accept: acceptWebP},
		{name: "legacy", path: "/sample.jpg", accept: "*/*"},
	} {
		t.Run("cold_burst_"+tc.name, func(t *testing.T) {
			_, exDir, mDir := setupIsolatedExtraParamsTest(t, false)
			burstApp := fiber.New()
			burstApp.Get("/*", Convert)

			const callers = 8
			statuses := make([]int, callers)
			start := make(chan struct{})
			var wg sync.WaitGroup
			wg.Add(callers)
			for i := range callers {
				go func(idx int) {
					defer wg.Done()
					<-start
					r, _ := requestRawPathToServer(fmt.Sprintf("%s?width=%d", tc.path, 101+idx), "127.0.0.1:3333", burstApp, chromeUA, tc.accept)
					if r != nil {
						statuses[idx] = r.StatusCode
						r.Body.Close()
					}
				}(i)
			}
			close(start)
			wg.Wait()

			for idx, status := range statuses {
				assert.Equal(t, http.StatusOK, status, "caller %d", idx)
			}
			assert.Equal(t, int64(1), helper.FileCount(mDir))
			assert.Equal(t, int64(1), helper.FileCount(exDir))
		})
	}
}

func TestExtraParamsEnabledResizesAndNormalizesCacheKeys(t *testing.T) {
	_, exhaustDir, metaDir := setupIsolatedExtraParamsTest(t, true)
	app := fiber.New()
	app.Get("/*", Convert)

	respResized, dataResized := requestRawPathToServer("/sample.jpg?width=16&height=16", "127.0.0.1:3333", app, curlUA, "*/*")
	require.NotNil(t, respResized)
	defer respResized.Body.Close()
	assert.Equal(t, http.StatusOK, respResized.StatusCode)
	w, h := decodeImageDims(t, dataResized)
	assert.Equal(t, 16, w)
	assert.Equal(t, 16, h)

	// Canonicalization: ?width=32 and ?width=0032 share cache/metadata entries.
	r1, _ := requestRawPathToServer("/sample.png?width=32", "127.0.0.1:3333", app, chromeUA, acceptWebP)
	require.NotNil(t, r1)
	r1.Body.Close()
	assert.Equal(t, http.StatusOK, r1.StatusCode)
	exhaustAfter32 := helper.FileCount(exhaustDir)
	metaAfter32 := helper.FileCount(metaDir)

	r2, _ := requestRawPathToServer("/sample.png?width=0032", "127.0.0.1:3333", app, chromeUA, acceptWebP)
	require.NotNil(t, r2)
	r2.Body.Close()
	assert.Equal(t, http.StatusOK, r2.StatusCode)
	assert.Equal(t, exhaustAfter32, helper.FileCount(exhaustDir))
	assert.Equal(t, metaAfter32, helper.FileCount(metaDir))

	// Invalid/non-positive values normalize to the bare path entry.
	r3, _ := requestRawPathToServer("/sample.png", "127.0.0.1:3333", app, chromeUA, acceptWebP)
	require.NotNil(t, r3)
	r3.Body.Close()
	assert.Equal(t, http.StatusOK, r3.StatusCode)
	exhaustAfterBare := helper.FileCount(exhaustDir)
	metaAfterBare := helper.FileCount(metaDir)

	r4, _ := requestRawPathToServer("/sample.png?width=abc&height=-10&max_width=0", "127.0.0.1:3333", app, chromeUA, acceptWebP)
	require.NotNil(t, r4)
	r4.Body.Close()
	assert.Equal(t, http.StatusOK, r4.StatusCode)
	assert.Equal(t, exhaustAfterBare, helper.FileCount(exhaustDir))
	assert.Equal(t, metaAfterBare, helper.FileCount(metaDir))
}
