package helper

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path"
	"regexp"
	"strconv"
	"webp_server_go/config"

	"github.com/buckket/go-blurhash"
	"github.com/davidbyttow/govips/v2/vips"
	log "github.com/sirupsen/logrus"
	"golang.org/x/sync/singleflight"
)

var (
	httpRegexp    = regexp.MustCompile(config.HttpRegexp)
	metadataGroup singleflight.Group
)

func normalizePositiveIntParam(raw string) string {
	if raw == "" {
		return ""
	}
	v, err := strconv.Atoi(raw)
	if err != nil || v <= 0 {
		return ""
	}
	return strconv.Itoa(v)
}

// Get ID and filepath
// For remote URLs, metadata id is generated from full URL.
func getId(p string, subdir string) (id string, filePath string, santizedPath string) {
	if httpRegexp.MatchString(p) {
		fileID := HashString(p)
		return fileID, path.Join(config.Config.RemoteRawPath, subdir, fileID) + path.Ext(p), ""
	}
	parsed, _ := url.Parse(p)
	var width, height, maxWidth, maxHeight string
	if config.Config.EnableExtraParams {
		query := parsed.Query()
		width = normalizePositiveIntParam(query.Get("width"))
		height = normalizePositiveIntParam(query.Get("height"))
		maxWidth = normalizePositiveIntParam(query.Get("max_width"))
		maxHeight = normalizePositiveIntParam(query.Get("max_height"))
	}
	// santizedPath will be /webp_server.jpg?width=200&height=&max_width=&max_height= in local mode when requesting /webp_server.jpg?width=200
	// santizedPath will be https://docs.webp.sh/images/webp_server.jpg?width=400 in proxy mode when requesting /images/webp_server.jpg?width=400 with IMG_PATH = https://docs.webp.sh
	santizedPath = parsed.Path + "?width=" + width + "&height=" + height + "&max_width=" + maxWidth + "&max_height=" + maxHeight
	id = HashString(santizedPath)
	filePath = path.Join(config.Config.ImgPath, parsed.Path)

	return id, filePath, santizedPath
}

func ReadMetadata(p, etag string, subdir string) (config.MetaFile, error) {
	// Try to read metadata. If missing/corrupt, rebuild once.
	var id, _, _ = getId(p, subdir)
	metadataPath := path.Join(config.Config.MetadataPath, subdir, id+".json")

	readAndUnmarshal := func() (config.MetaFile, error) {
		var metadata config.MetaFile
		buf, err := os.ReadFile(metadataPath)
		if err != nil {
			return config.MetaFile{}, err
		}
		if err := json.Unmarshal(buf, &metadata); err != nil {
			return config.MetaFile{}, err
		}
		return metadata, nil
	}

	if data, err := readAndUnmarshal(); err == nil {
		return data, nil
	} else {
		log.Warnf("read metadata failed, rebuilding: %s", err)
	}

	v, err, _ := metadataGroup.Do(metadataPath, func() (any, error) {
		if data, err := readAndUnmarshal(); err == nil {
			return data, nil
		}
		// Rebuild metadata once, then try reading again.
		rebuilt, err := WriteMetadata(p, etag, subdir)
		if err != nil {
			return rebuilt, fmt.Errorf("failed to rebuild metadata at %s: %w", metadataPath, err)
		}
		data, err := readAndUnmarshal()
		if err != nil {
			return config.MetaFile{}, fmt.Errorf("failed to read metadata at %s after rebuild: %w", metadataPath, err)
		}
		return data, nil
	})
	meta, _ := v.(config.MetaFile)
	return meta, err
}

func WriteMetadata(p, etag string, subdir string) (config.MetaFile, error) {
	metadataDir := path.Join(config.Config.MetadataPath, subdir)

	var id, filepath, sant = getId(p, subdir)

	var data = config.MetaFile{
		Id: id,
	}

	if etag != "" {
		data.Path = p
		data.Checksum = HashString(etag)
	} else {
		data.Path = sant
		data.Checksum = HashFile(filepath)
	}

	// Only get image metadata if the file has image extension
	if CheckImageExtension(filepath) {
		imageMeta := getImageMeta(filepath)
		data.ImageMeta = imageMeta
	}

	if err := os.MkdirAll(metadataDir, 0755); err != nil {
		return data, fmt.Errorf("create metadata dir %s: %w", metadataDir, err)
	}

	buf, err := json.Marshal(data)
	if err != nil {
		return data, fmt.Errorf("marshal metadata %s: %w", data.Id, err)
	}

	metadataPath := path.Join(config.Config.MetadataPath, subdir, data.Id+".json")
	if err := WriteFileAtomic(metadataPath, buf, 0644); err != nil {
		return data, fmt.Errorf("write metadata file %s: %w", metadataPath, err)
	}
	return data, nil
}

func getImageMeta(filePath string) (metadata config.ImageMeta) {
	importParams := vips.NewImportParams()
	importParams.FailOnError.Set(false)
	importParams.NumPages.Set(-1)
	img, err := vips.LoadImageFromFile(filePath, importParams)
	if err != nil {
		log.Warnf("Could not load %s: %s", filePath, err)
		return metadata
	}
	defer img.Close()
	var colorspace string
	switch img.Interpretation() {
	case vips.InterpretationSRGB:
		colorspace = "sRGB"
	case vips.InterpretationYXY:
		colorspace = "YXY"
	case vips.InterpretationFourier:
		colorspace = "Fourier"
	case vips.InterpretationGrey16:
		colorspace = "Grey16"
	case vips.InterpretationMatrix:
		colorspace = "Matrix"
	case vips.InterpretationScRGB:
		colorspace = "scRGB"
	case vips.InterpretationHSV:
		colorspace = "HSV"
	default:
		colorspace = "Unknown"
	}
	// Get image size
	height := img.Metadata().Height
	width := img.Metadata().Width
	numPages := img.Metadata().Pages
	if numPages > 1 {
		height = height / numPages
	}
	var imgFormat string
	switch img.Format() {
	case vips.ImageTypeJPEG:
		imgFormat = "jpeg"
	case vips.ImageTypePNG:
		imgFormat = "png"
	case vips.ImageTypeWEBP:
		imgFormat = "webp"
	case vips.ImageTypeAVIF:
		imgFormat = "avif"
	case vips.ImageTypeGIF:
		imgFormat = "gif"
	case vips.ImageTypeBMP:
		imgFormat = "bmp"
	default:
		imgFormat = "unknown"
	}

	var fileSize int
	if stat, err := os.Stat(filePath); err == nil {
		fileSize = int(stat.Size())
	} else {
		log.Warnf("Could not stat %s: %s", filePath, err)
	}

	metadata = config.ImageMeta{
		Width:      width,
		Height:     height,
		Format:     imgFormat,
		Colorspace: colorspace,
		NumPages:   numPages,
		Size:       fileSize,
	}

	// Get blurhash using low-memory thumbnail loading when possible.
	// Pass nil import params because setting NumPages adds "[n=1]", which JPEG/PNG loaders reject.
	thumbImg, err := vips.LoadThumbnailFromFile(filePath, 32, 32, vips.InterestingAttention, vips.SizeBoth, nil)
	if err == nil {
		defer thumbImg.Close()
	} else {
		log.Warnf("Could not load thumbnail for %s: %s, falling back to full image", filePath, err)
		_ = img.Thumbnail(32, 32, vips.InterestingAttention)
		thumbImg = img
	}

	imageImage, err := thumbImg.ToImage(vips.NewDefaultExportParams())
	if err != nil {
		log.Error("Error in img.ToImage", err)
		return
	}

	blurHash, err := blurhash.Encode(4, 3, imageImage)
	if err != nil {
		log.Error("Error in blurhash", err)
		return
	}

	metadata.Blurhash = blurHash

	return metadata
}

func DeleteMetadata(p string, subdir string) {
	var id, _, _ = getId(p, subdir)
	metadataPath := path.Join(config.Config.MetadataPath, subdir, id+".json")
	err := os.Remove(metadataPath)
	if err != nil {
		log.Warnln("failed to delete metadata", err)
	}
}
