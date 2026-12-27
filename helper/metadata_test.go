package helper

import (
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"webp_server_go/config"
)

func TestGetId(t *testing.T) {
	oldImgPath := config.Config.ImgPath
	oldRemoteRawPath := config.Config.RemoteRawPath
	oldEnableExtraParams := config.Config.EnableExtraParams
	t.Cleanup(func() {
		config.Config.ImgPath = oldImgPath
		config.Config.RemoteRawPath = oldRemoteRawPath
		config.Config.EnableExtraParams = oldEnableExtraParams
	})

	config.Config.ImgPath = "./pics"
	config.Config.RemoteRawPath = "remote-raw"
	p := "https://example.com/image.jpg?width=200&height=300"

	t.Run("remote url", func(t *testing.T) {
		id, jointPath, santizedPath := getId(p, "")

		expectedId := HashString(p)
		expectedPath := "remote-raw/8d8576343c4cb816.jpg?width=200&height=300"
		expectedSantizedPath := ""
		if id != expectedId || jointPath != expectedPath || santizedPath != expectedSantizedPath {
			t.Errorf("Test case 1 failed: Expected (%s, %s, %s), but got (%s, %s, %s)",
				expectedId, expectedPath, expectedSantizedPath, id, jointPath, santizedPath)
		}
	})
	t.Run("local path with extra params disabled", func(t *testing.T) {
		config.Config.EnableExtraParams = false
		localURI := "/image.jpg?width=400&height=500"
		id, jointPath, santizedPath := getId(localURI, "")

		parsed, _ := url.Parse(localURI)
		expectedSantizedPath := parsed.Path + "?width=&height=&max_width=&max_height="
		expectedId := HashString(expectedSantizedPath)
		expectedPath := path.Join(config.Config.ImgPath, parsed.Path)
		if id != expectedId || jointPath != expectedPath || santizedPath != expectedSantizedPath {
			t.Errorf("Expected (%s, %s, %s), got (%s, %s, %s)",
				expectedId, expectedPath, expectedSantizedPath, id, jointPath, santizedPath)
		}
	})
	t.Run("local path with extra params enabled", func(t *testing.T) {
		config.Config.EnableExtraParams = true
		localURI := "/image.jpg?width=400&height=500"
		id, jointPath, santizedPath := getId(localURI, "")

		parsed, _ := url.Parse(localURI)
		expectedSantizedPath := parsed.Path + "?width=400&height=500&max_width=&max_height="
		expectedId := HashString(expectedSantizedPath)
		expectedPath := path.Join(config.Config.ImgPath, parsed.Path)
		if id != expectedId || jointPath != expectedPath || santizedPath != expectedSantizedPath {
			t.Errorf("Expected (%s, %s, %s), got (%s, %s, %s)",
				expectedId, expectedPath, expectedSantizedPath, id, jointPath, santizedPath)
		}
	})
	t.Run("local path with extra params enabled normalizes invalid values", func(t *testing.T) {
		config.Config.EnableExtraParams = true
		localURI := "/image.jpg?width=abc&height=-5&max_width=0&max_height=0080"
		id, jointPath, santizedPath := getId(localURI, "")

		parsed, _ := url.Parse(localURI)
		expectedSantizedPath := parsed.Path + "?width=&height=&max_width=&max_height=80"
		expectedId := HashString(expectedSantizedPath)
		expectedPath := path.Join(config.Config.ImgPath, parsed.Path)
		if id != expectedId || jointPath != expectedPath || santizedPath != expectedSantizedPath {
			t.Errorf("Expected (%s, %s, %s), got (%s, %s, %s)",
				expectedId, expectedPath, expectedSantizedPath, id, jointPath, santizedPath)
		}
	})
}

func TestGetImageMetaReportsFileSizeAndBlurhash(t *testing.T) {
	imagePath := "../pics/webp_server.jpg"
	stat, err := os.Stat(imagePath)
	if err != nil {
		t.Fatalf("stat %s: %v", imagePath, err)
	}

	meta := getImageMeta(imagePath)
	if meta.Width <= 0 || meta.Height <= 0 {
		t.Fatalf("expected positive dimensions, got %dx%d", meta.Width, meta.Height)
	}
	if meta.Format != "jpeg" {
		t.Fatalf("expected format jpeg, got %q", meta.Format)
	}
	if meta.Blurhash == "" {
		t.Fatalf("expected non-empty blurhash")
	}
	if meta.Size != int(stat.Size()) {
		t.Fatalf("expected size %d, got %d", stat.Size(), meta.Size)
	}
}

func TestReadMetadataConcurrentSingleflight(t *testing.T) {
	oldImgPath := config.Config.ImgPath
	oldMetadataPath := config.Config.MetadataPath
	oldRemoteRawPath := config.Config.RemoteRawPath
	oldEnableExtraParams := config.Config.EnableExtraParams
	t.Cleanup(func() {
		config.Config.ImgPath = oldImgPath
		config.Config.MetadataPath = oldMetadataPath
		config.Config.RemoteRawPath = oldRemoteRawPath
		config.Config.EnableExtraParams = oldEnableExtraParams
	})

	tmpDir := t.TempDir()
	imgDir := filepath.Join(tmpDir, "pics")
	metadataDir := filepath.Join(tmpDir, "metadata")
	if err := os.MkdirAll(imgDir, 0o755); err != nil {
		t.Fatalf("mkdir imgDir: %v", err)
	}
	src, err := os.ReadFile("../pics/webp_server.jpg")
	if err != nil {
		t.Fatalf("read sample image: %v", err)
	}
	if err := os.WriteFile(filepath.Join(imgDir, "sample.jpg"), src, 0o600); err != nil {
		t.Fatalf("write sample image: %v", err)
	}

	config.Config.ImgPath = imgDir
	config.Config.MetadataPath = metadataDir
	config.Config.RemoteRawPath = filepath.Join(tmpDir, "remote-raw")
	config.Config.EnableExtraParams = false

	const callers = 8
	results := make([]config.MetaFile, callers)
	errs := make([]error, callers)
	start := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(callers)
	for i := range callers {
		go func(idx int) {
			defer wg.Done()
			<-start
			results[idx], errs[idx] = ReadMetadata("/sample.jpg?width=100", "", config.LocalHostAlias)
		}(i)
	}
	close(start)
	wg.Wait()

	for i := range callers {
		if errs[i] != nil {
			t.Fatalf("caller %d failed: %v", i, errs[i])
		}
		if results[i].Id == "" || results[i].Width <= 0 || results[i].Height <= 0 || results[i].Blurhash == "" {
			t.Fatalf("caller %d returned incomplete metadata: %+v", i, results[i])
		}
		if results[i].Id != results[0].Id || results[i].Size != results[0].Size {
			t.Fatalf("caller %d mismatched metadata: got %+v, want %+v", i, results[i], results[0])
		}
	}
}

func TestWriteAndReadMetadataSuccess(t *testing.T) {
	tmpDir := t.TempDir()
	imgDir := filepath.Join(tmpDir, "pics")
	metadataDir := filepath.Join(tmpDir, "metadata")

	config.Config.ImgPath = imgDir
	config.Config.MetadataPath = metadataDir
	config.Config.RemoteRawPath = filepath.Join(tmpDir, "remote-raw")

	requireNoError := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	}

	requireNoError(os.MkdirAll(imgDir, 0o755))
	imagePath := filepath.Join(imgDir, "test.jpg")
	requireNoError(os.WriteFile(imagePath, []byte("fake image bytes"), 0o600))

	// Use URI-style local path to match getId() local branch behavior.
	uri := "/test.jpg?width=200"

	written, err := WriteMetadata(uri, "", config.LocalHostAlias)
	requireNoError(err)
	if written.Id == "" {
		t.Fatalf("expected metadata id to be set")
	}

	read, err := ReadMetadata(uri, "", config.LocalHostAlias)
	requireNoError(err)
	if read.Id != written.Id {
		t.Fatalf("expected same metadata id, got %s and %s", read.Id, written.Id)
	}
}

func TestReadMetadataReturnsErrorWhenMetadataPathUnavailable(t *testing.T) {
	tmpDir := t.TempDir()
	imgDir := filepath.Join(tmpDir, "pics")
	blockedPath := filepath.Join(tmpDir, "metadata-file")

	config.Config.ImgPath = imgDir
	config.Config.MetadataPath = blockedPath
	config.Config.RemoteRawPath = filepath.Join(tmpDir, "remote-raw")

	if err := os.MkdirAll(imgDir, 0o755); err != nil {
		t.Fatalf("failed to create image dir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(imgDir, "test.jpg"), []byte("fake image bytes"), 0o600); err != nil {
		t.Fatalf("failed to write test image: %v", err)
	}
	// Make metadata base path a regular file so MkdirAll(path.Join(base, subdir)) fails.
	if err := os.WriteFile(blockedPath, []byte("not a dir"), 0o600); err != nil {
		t.Fatalf("failed to create blocked metadata path: %v", err)
	}

	_, err := ReadMetadata("/test.jpg?width=100", "", config.LocalHostAlias)
	if err == nil {
		t.Fatalf("expected error when metadata path is unavailable")
	}
	if !strings.Contains(strings.ToLower(err.Error()), "metadata") {
		t.Fatalf("expected metadata-related error, got: %v", err)
	}
}
