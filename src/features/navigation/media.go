package navigation

import (
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"

	"dossier/src/shared/atomicfile"
	"dossier/src/shared/filetypes"
	"dossier/src/shared/pathkeys"
	"dossier/src/shared/session"
	"dossier/src/shared/visibility"
)

// fileRoute serves the media of the open dossier to the reader.
const fileRoute = "/dossier-file/"

// servedPreviews are the only kinds of file the route serves. Source,
// HTML and anything else never leave the backend as a document.
var servedPreviews = map[filetypes.Preview]bool{
	filetypes.PreviewImage: true, filetypes.PreviewPDF: true,
	filetypes.PreviewAudio: true, filetypes.PreviewVideo: true,
}

// FileAddress returns where the reader loads a media file. The address
// carries the sequence of the dossier, so a page of a previous dossier
// cannot load a file of the next one.
func FileAddress(current *session.Session, relativePath string, information fs.FileInfo) string {
	elements := strings.Split(relativePath, "/")
	for index, element := range elements {
		elements[index] = url.PathEscape(element)
	}
	return fileRoute + strconv.FormatUint(current.Sequence, 10) + "/" + strings.Join(elements, "/") +
		"?v=" + strconv.FormatInt(information.ModTime().UnixNano(), 36)
}

// MediaMiddleware serves images, PDFs, audio and video of the open
// dossier. The path is resolved in the backend, checked against the
// visibility rules and refused when it is a link, outside the root or not
// a media type. Responses are sandboxed and never sniffed.
//
//wails:ignore
func (service *Service) MediaMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if !strings.HasPrefix(request.URL.Path, fileRoute) {
			next.ServeHTTP(writer, request)
			return
		}
		if request.Method != http.MethodGet && request.Method != http.MethodHead {
			http.Error(writer, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
			return
		}
		rest := strings.TrimPrefix(request.URL.Path, fileRoute)
		separator := strings.Index(rest, "/")
		current := service.holder.Peek()
		if separator <= 0 || current == nil {
			http.NotFound(writer, request)
			return
		}
		sequence, err := strconv.ParseUint(rest[:separator], 10, 64)
		relativePath := rest[separator+1:]
		if err != nil || sequence != current.Sequence || pathkeys.Escapes(relativePath) {
			http.NotFound(writer, request)
			return
		}
		target := pathkeys.Normalize(relativePath)
		class := current.Rules().Classify(target, false)
		if class != visibility.ClassVisible && class != visibility.ClassInbox {
			http.NotFound(writer, request)
			return
		}
		fileType := filetypes.Detect(pathkeys.Base(target), false)
		if !servedPreviews[fileType.Preview] || fileType.MIME == "" {
			http.Error(writer, http.StatusText(http.StatusForbidden), http.StatusForbidden)
			return
		}
		absolute, information, err := current.Locate(target)
		if err != nil || information == nil || !information.Mode().IsRegular() || atomicfile.Dataless(information) {
			http.NotFound(writer, request)
			return
		}
		file, err := os.Open(absolute)
		if err != nil {
			http.NotFound(writer, request)
			return
		}
		defer file.Close()
		header := writer.Header()
		header.Set("Content-Type", fileType.MIME)
		header.Set("X-Content-Type-Options", "nosniff")
		// An SVG or a PDF shown through this route runs no script and
		// loads nothing from the network.
		header.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; sandbox")
		header.Set("Cache-Control", "private, no-cache")
		http.ServeContent(writer, request, "", information.ModTime(), file)
	})
}
