package session

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"strings"

	_ "golang.org/x/image/webp"
)

const (
	MaxImages          = 4
	MaxImageBytes      = 2 << 20
	MaxTotalImageBytes = 4 << 20
)

type Image struct {
	DataURL string `json:"dataUrl"`
}

type imagesKey struct{}

func WithImages(ctx context.Context, images []Image) context.Context {
	return context.WithValue(ctx, imagesKey{}, images)
}

func Images(ctx context.Context) []Image {
	images, _ := ctx.Value(imagesKey{}).([]Image)
	return images
}

// Bound peak decoded pixel memory across concurrent direct and relayed requests.
var decodeSlots = make(chan struct{}, 2)

// ValidateImages checks both the claimed type and the encoded pixels. Limit
// dimensions before decoding and never resolve a URL or host filesystem path.
func ValidateImages(images []Image) error {
	if len(images) > MaxImages {
		return fmt.Errorf("%w: at most four images", ErrInvalid)
	}
	decodeSlots <- struct{}{}
	defer func() { <-decodeSlots }()
	total := 0
	for _, img := range images {
		prefix, encoded, ok := strings.Cut(img.DataURL, ",")
		if !ok || len(encoded) > base64.StdEncoding.EncodedLen(MaxImageBytes) || strings.ContainsAny(encoded, "\r\n") {
			return fmt.Errorf("%w: invalid or oversized image", ErrInvalid)
		}
		data, err := base64.StdEncoding.Strict().DecodeString(encoded)
		total += len(data)
		if err != nil || len(data) > MaxImageBytes || total > MaxTotalImageBytes {
			return fmt.Errorf("%w: invalid image or size limit exceeded", ErrInvalid)
		}
		cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
		if err != nil || (format != "jpeg" && format != "png" && format != "webp") || prefix != "data:image/"+format+";base64" ||
			cfg.Width < 1 || cfg.Height < 1 || cfg.Width > 8192 || cfg.Height > 8192 || cfg.Width*cfg.Height > 16<<20 {
			return fmt.Errorf("%w: unsupported image or dimensions", ErrInvalid)
		}
		if _, _, err := image.Decode(bytes.NewReader(data)); err != nil {
			return fmt.Errorf("%w: corrupt image", ErrInvalid)
		}
	}
	return nil
}
