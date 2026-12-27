package encoder

import (
	"os"
	"path"
	"runtime"
	"strings"
	"sync"
	"webp_server_go/config"
	"webp_server_go/helper"

	"golang.org/x/sync/singleflight"

	"github.com/davidbyttow/govips/v2/vips"
	log "github.com/sirupsen/logrus"
)

var (
	boolFalse   vips.BoolParameter
	intMinusOne vips.IntParameter
	// Source image encoder ignore list for WebP and AVIF
	// We shouldn't convert Unknown and AVIF to WebP
	webpIgnore = []vips.ImageType{vips.ImageTypeUnknown, vips.ImageTypeAVIF}
	// We shouldn't convert Unknown,AVIF and GIF to AVIF
	avifIgnore = append(webpIgnore, vips.ImageTypeGIF)
	// Ensure only one image is being converted at a time
	convertGroup  singleflight.Group
	encodeSemOnce sync.Once
	encodeSem     chan struct{}
)

func acquireEncodeSlot() {
	encodeSemOnce.Do(func() {
		limit := config.Jobs
		if limit <= 0 {
			limit = runtime.NumCPU()
		}
		if limit < 1 {
			limit = 1
		}
		encodeSem = make(chan struct{}, limit)
	})
	encodeSem <- struct{}{}
}

func releaseEncodeSlot() {
	<-encodeSem
}

func init() {
	vips.LoggingSettings(nil, vips.LogLevelError)
	vips.Startup(&vips.Config{
		ConcurrencyLevel: runtime.NumCPU(),
	})
	boolFalse.Set(false)
	intMinusOne.Set(-1)
}

func loadImage(filename string) (*vips.ImageRef, error) {
	img, err := vips.LoadImageFromFile(filename, &vips.ImportParams{
		FailOnError: boolFalse,
		NumPages:    intMinusOne,
	})
	return img, err
}

func ConvertFilter(rawPath, jxlPath, avifPath, webpPath string, extraParams config.ExtraParams, supportedFormats map[string]bool, c chan int) {
	var wg sync.WaitGroup
	if !helper.ImageExists(avifPath) && config.Config.EnableAVIF && supportedFormats["avif"] {
		wg.Go(func() {
			convertOnce(rawPath, avifPath, "avif", extraParams)
		})
	}

	if !helper.ImageExists(webpPath) && config.Config.EnableWebP && supportedFormats["webp"] {
		wg.Go(func() {
			convertOnce(rawPath, webpPath, "webp", extraParams)
		})
	}

	if !helper.ImageExists(jxlPath) && config.Config.EnableJXL && supportedFormats["jxl"] {
		wg.Go(func() {
			convertOnce(rawPath, jxlPath, "jxl", extraParams)
		})
	}

	wg.Wait()

	if c != nil {
		c <- 1
	}
}

func convertOnce(rawPath, optimizedPath, imageType string, extraParams config.ExtraParams) {
	_, err, _ := convertGroup.Do(optimizedPath, func() (any, error) {
		// check if image is already being converted
		if helper.ImageExists(optimizedPath) {
			return nil, nil
		}
		acquireEncodeSlot()
		defer releaseEncodeSlot()
		return nil, convertImage(rawPath, optimizedPath, imageType, extraParams)
	})
	if err != nil {
		log.Errorln(err)
	}
}

func convertImage(rawPath, optimizedPath, imageType string, extraParams config.ExtraParams) error {
	// we need to create dir first
	var err = os.MkdirAll(path.Dir(optimizedPath), 0755)
	if err != nil {
		log.Error(err.Error())
	}
	// If original image is NEF, convert NEF image to JPG first
	if strings.HasSuffix(strings.ToLower(rawPath), ".nef") {
		var convertedRaw, converted = ConvertRawToJPG(rawPath, optimizedPath)
		// If converted, use converted file as raw
		if converted {
			// Use converted file(JPG) as raw input for further conversion
			rawPath = convertedRaw
			// Remove converted file after conversion
			defer func() {
				log.Infoln("Removing intermediate conversion file:", convertedRaw)
				err := os.Remove(convertedRaw)
				if err != nil {
					log.Warnln("failed to delete converted file", err)
				}
			}()
		}
	}

	// Image is only opened here
	img, err := loadImage(rawPath)
	if err != nil {
		log.Warnf("Can't load source image: %v", err)
		return err
	}
	defer img.Close()

	// Pre-process image(auto rotate, resize, etc.)
	err = preProcessImage(img, imageType, extraParams)
	if err != nil {
		log.Warnf("Can't pre-process source image: %v", err)
		return err
	}

	// If image is already in the target format, just copy it
	imageFormat := img.Format()

	switch imageType {
	case "webp":
		if imageFormat == vips.ImageTypeWEBP {
			log.Infof("Image is already in WebP format, copying %s to %s", rawPath, optimizedPath)
			return helper.CopyFile(rawPath, optimizedPath)
		} else {
			err = webpEncoder(img, rawPath, optimizedPath)
		}
	case "avif":
		if imageFormat == vips.ImageTypeAVIF {
			log.Infof("Image is already in AVIF format, copying %s to %s", rawPath, optimizedPath)
			return helper.CopyFile(rawPath, optimizedPath)
		} else {
			err = avifEncoder(img, rawPath, optimizedPath)
		}
	case "jxl":
		if imageFormat == vips.ImageTypeJXL {
			log.Infof("Image is already in JXL format, copying %s to %s", rawPath, optimizedPath)
			return helper.CopyFile(rawPath, optimizedPath)
		} else {
			err = jxlEncoder(img, rawPath, optimizedPath)
		}
	}

	return err
}

func jxlEncoder(img *vips.ImageRef, rawPath string, optimizedPath string) error {
	var (
		buf     []byte
		quality = config.Config.Quality
		err     error
	)

	// If quality >= 100, we use lossless mode
	if quality >= 100 {
		buf, _, err = img.ExportJxl(&vips.JxlExportParams{
			Effort:   1,
			Tier:     4,
			Lossless: true,
			Distance: 1.0,
		})
	} else {
		buf, _, err = img.ExportJxl(&vips.JxlExportParams{
			Effort:   1,
			Tier:     4,
			Quality:  quality,
			Lossless: false,
			Distance: 1.0,
		})
	}

	if err != nil {
		log.Warnf("Can't encode source image: %v to JXL", err)
		return err
	}

	if err := helper.WriteFileAtomic(optimizedPath, buf, 0600); err != nil {
		log.Error(err)
		return err
	}

	convertLog("JXL", rawPath, optimizedPath, quality)
	return nil
}

func avifEncoder(img *vips.ImageRef, rawPath string, optimizedPath string) error {
	var (
		buf     []byte
		quality = config.Config.Quality
		err     error
	)

	// If quality >= 100, we use lossless mode
	if quality >= 100 {
		buf, _, err = img.ExportAvif(&vips.AvifExportParams{
			Lossless:      true,
			StripMetadata: config.Config.StripMetadata,
		})
	} else {
		buf, _, err = img.ExportAvif(&vips.AvifExportParams{
			Quality:       quality,
			Lossless:      false,
			StripMetadata: config.Config.StripMetadata,
		})
	}

	if err != nil {
		log.Warnf("Can't encode source image: %v to AVIF", err)
		return err
	}

	if err := helper.WriteFileAtomic(optimizedPath, buf, 0600); err != nil {
		log.Error(err)
		return err
	}

	convertLog("AVIF", rawPath, optimizedPath, quality)
	return nil
}

func webpEncoder(img *vips.ImageRef, rawPath string, optimizedPath string) error {
	var (
		buf     []byte
		quality = config.Config.Quality
		err     error
	)

	// If quality >= 100, we use lossless mode
	if quality >= 100 {
		// Lossless mode will not encounter problems as below, because in libvips as code below
		// 	config.method = ExUtilGetInt(argv[++c], 0, &parse_error);
		//   use_lossless_preset = 0;   // disable -z option
		buf, _, err = img.ExportWebp(&vips.WebpExportParams{
			Lossless:      true,
			StripMetadata: config.Config.StripMetadata,
		})
	} else {
		// If some special images cannot encode with default ReductionEffort(0), then retry from 0 to 6
		// Example: https://github.com/webp-sh/webp_server_go/issues/234
		ep := vips.WebpExportParams{
			Quality:       quality,
			Lossless:      false,
			StripMetadata: config.Config.StripMetadata,
		}
		for i := range 7 {
			ep.ReductionEffort = i
			buf, _, err = img.ExportWebp(&ep)
			if err != nil && strings.Contains(err.Error(), "unable to encode") {
				log.Warnf("Can't encode image to WebP with ReductionEffort %d, trying higher value...", i)
			} else if err != nil {
				log.Warnf("Can't encode source image to WebP:%v", err)
				break
			} else {
				break
			}
		}
	}

	if err != nil {
		log.Warnf("Can't encode source image: %v to WebP", err)
		return err
	}

	if err := helper.WriteFileAtomic(optimizedPath, buf, 0600); err != nil {
		log.Error(err)
		return err
	}

	convertLog("WebP", rawPath, optimizedPath, quality)
	return nil
}

func convertLog(itype, rawPath string, optimizedPath string, quality int) {
	oldf, err := os.Stat(rawPath)
	if err != nil {
		log.Error(err)
		return
	}

	newf, err := os.Stat(optimizedPath)
	if err != nil {
		log.Error(err)
		return
	}
	log.Infof("%s@%d%%: %s->%s %d->%d %.2f%% deflated", itype, quality,
		rawPath, optimizedPath, oldf.Size(), newf.Size(), float32(newf.Size())/float32(oldf.Size())*100)
}
