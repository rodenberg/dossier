package catalog

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/png"
	"net/http"
	"strings"

	// Decoders of the accepted icon formats.
	_ "image/jpeg"

	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"

	"dossier/src/domain"
	"dossier/src/shared/atomicfile"
	"dossier/src/shared/failures"
	"dossier/src/shared/session"
)

// Limits of an uploaded icon image.
const (
	maximumIconBytes     = 5 * 1024 * 1024
	maximumIconDimension = 8192
	iconSize             = 128
	assetRoute           = "/dossier-asset/"
)

// Asset is a stored icon image.
type Asset struct {
	ID      string `json:"id"`
	Address string `json:"address"`
}

var acceptedIconFormats = map[string]bool{"png": true, "jpeg": true, "webp": true}

// SaveIcon stores an icon chosen for a project or a company. It accepts
// PNG, JPEG or WebP up to 5 MB, checks the dimensions before decoding,
// crops a centered square and keeps a 128 pixel PNG without metadata.
// Identical images are stored once.
func (service *Service) SaveIcon(mutation domain.Mutation, encoded string) (Asset, error) {
	current, err := service.holder.Writable(mutation.WorkspaceID)
	if err != nil {
		return Asset{}, err
	}
	if comma := strings.Index(encoded, ","); strings.HasPrefix(encoded, "data:") && comma >= 0 {
		encoded = encoded[comma+1:]
	}
	if base64.StdEncoding.DecodedLen(len(encoded)) > maximumIconBytes+3 {
		return Asset{}, failures.New(failures.KindInvalidInput, "The image is larger than 5 MB.")
	}
	raw, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return Asset{}, failures.New(failures.KindInvalidInput, "The image could not be read.")
	}
	normalized, err := normalizeIcon(raw)
	if err != nil {
		return Asset{}, err
	}
	digest := atomicfile.SHA256(normalized)
	var identifier string
	if err := current.Catalog.QueryRow(`SELECT id FROM assets WHERE sha256 = ?`, digest).Scan(&identifier); err == nil {
		return Asset{ID: identifier, Address: assetAddress(identifier)}, nil
	}
	identifier = domain.NewIdentifier()
	if _, err := current.Catalog.Exec(`INSERT INTO assets (id, sha256, mime, width, height, png) VALUES (?, ?, 'image/png', ?, ?, ?)`,
		identifier, digest, iconSize, iconSize, normalized); err != nil {
		return Asset{}, err
	}
	service.requestPublish(true)
	return Asset{ID: identifier, Address: assetAddress(identifier)}, nil
}

// normalizeIcon validates an image and returns its 128 pixel square PNG.
func normalizeIcon(raw []byte) ([]byte, error) {
	if len(raw) > maximumIconBytes {
		return nil, failures.New(failures.KindInvalidInput, "The image is larger than 5 MB.")
	}
	configuration, format, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil || !acceptedIconFormats[format] {
		return nil, failures.New(failures.KindInvalidInput, "Choose a PNG, JPEG or WebP image.")
	}
	if configuration.Width <= 0 || configuration.Height <= 0 ||
		configuration.Width > maximumIconDimension || configuration.Height > maximumIconDimension {
		return nil, failures.New(failures.KindInvalidInput, "The image dimensions are too large.")
	}
	source, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, failures.New(failures.KindInvalidInput, "The image could not be decoded.")
	}
	bounds := source.Bounds()
	side := min(bounds.Dx(), bounds.Dy())
	left := bounds.Min.X + (bounds.Dx()-side)/2
	top := bounds.Min.Y + (bounds.Dy()-side)/2
	square := image.Rect(left, top, left+side, top+side)
	target := image.NewRGBA(image.Rect(0, 0, iconSize, iconSize))
	draw.CatmullRom.Scale(target, target.Bounds(), source, square, draw.Over, nil)
	var output bytes.Buffer
	if err := png.Encode(&output, target); err != nil {
		return nil, failures.New(failures.KindInvalidInput, "The image could not be converted.")
	}
	return output.Bytes(), nil
}

// collectAssets deletes the icon images no catalog record references.
func (service *Service) collectAssets(current *session.Session) {
	_, _ = current.Catalog.Exec(`DELETE FROM assets WHERE id NOT IN (SELECT icon_id FROM projects WHERE icon_id IS NOT NULL)
		AND id NOT IN (SELECT icon_id FROM companies WHERE icon_id IS NOT NULL)`)
}

// AssetMiddleware serves the icon images of the open dossier.
//
//wails:ignore
func (service *Service) AssetMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if !strings.HasPrefix(request.URL.Path, assetRoute) {
			next.ServeHTTP(writer, request)
			return
		}
		current := service.holder.Peek()
		identifier := strings.TrimPrefix(request.URL.Path, assetRoute)
		var content []byte
		if current == nil || current.Catalog.QueryRow(`SELECT png FROM assets WHERE id = ?`, identifier).Scan(&content) != nil {
			http.NotFound(writer, request)
			return
		}
		writer.Header().Set("Content-Type", "image/png")
		writer.Header().Set("Cache-Control", "private, max-age=31536000, immutable")
		writer.Header().Set("X-Content-Type-Options", "nosniff")
		_, _ = writer.Write(content)
	})
}
