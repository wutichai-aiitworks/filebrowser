package fbhttp

import (
	"bytes"
	"io"
	"net/http"
	"regexp"
	"strings"

	"github.com/asticode/go-astisub"

	"github.com/filebrowser/filebrowser/v2/files"
)

var srtLineBreakTag = regexp.MustCompile(`(?i)<br(?:\s+[^>]*)?\s*/?>`)

// GHSA-448h-jr2h-3vhp: converting a subtitle parses the whole file in memory.
// Real subtitle files are a few hundred KB, so cap the input and the number of
// conversions running at once; together they bound the memory one client can
// make the server hold.
const maxSubtitleBytes = 5 << 20

var subtitleSlots = make(chan struct{}, 4)

// readSubtitle reads at most maxSubtitleBytes. The file can grow after the
// size check, so the limit is enforced on the bytes actually read.
func readSubtitle(r io.Reader) ([]byte, bool, error) {
	content, err := io.ReadAll(io.LimitReader(r, maxSubtitleBytes+1))
	if err != nil {
		return nil, false, err
	}
	return content, len(content) <= maxSubtitleBytes, nil
}

var subtitleHandler = withUser(func(w http.ResponseWriter, r *http.Request, d *data) (int, error) {
	if !d.user.Perm.Download {
		return http.StatusAccepted, nil
	}

	file, err := files.NewFileInfo(&files.FileOptions{
		Fs:         d.user.Fs,
		Path:       r.URL.Path,
		Modify:     d.user.Perm.Modify,
		Expand:     false,
		ReadHeader: d.server.TypeDetectionByHeader,
		Checker:    d,
	})
	if err != nil {
		return errToStatus(err), err
	}

	if file.IsDir {
		return http.StatusBadRequest, nil
	}

	return subtitleFileHandler(w, r, file)
})

func subtitleFileHandler(w http.ResponseWriter, r *http.Request, file *files.FileInfo) (int, error) {
	// if its not a subtitle file, reject
	if !files.IsSupportedSubtitle(file.Name) {
		return http.StatusBadRequest, nil
	}

	if target, err := file.Fs.Stat(file.Path); err != nil {
		return errToStatus(err), err
	} else if !target.Mode().IsRegular() {
		return http.StatusUnsupportedMediaType, nil
	}
	if file.Size > maxSubtitleBytes {
		return http.StatusRequestEntityTooLarge, nil
	}

	fd, err := file.Fs.Open(file.Path)
	if err != nil {
		return http.StatusInternalServerError, err
	}
	defer fd.Close()

	// load subtitle for conversion to vtt
	var sub *astisub.Subtitles
	isSRT := strings.HasSuffix(file.Name, ".srt")
	if isSRT || strings.HasSuffix(file.Name, ".ass") || strings.HasSuffix(file.Name, ".ssa") {
		select {
		case subtitleSlots <- struct{}{}:
			defer func() { <-subtitleSlots }()
		case <-r.Context().Done():
			return http.StatusServiceUnavailable, nil
		}

		content, ok, readErr := readSubtitle(fd)
		if readErr != nil {
			return http.StatusInternalServerError, readErr
		}
		if !ok {
			return http.StatusRequestEntityTooLarge, nil
		}
		if isSRT {
			sub, err = astisub.ReadFromSRT(bytes.NewReader(normalizeSRTLineBreaks(content)))
		} else {
			sub, err = astisub.ReadFromSSA(bytes.NewReader(content))
		}
	}
	if err != nil {
		return http.StatusInternalServerError, err
	}

	setContentDisposition(w, r, file)
	w.Header().Add("Content-Security-Policy", `script-src 'none';`)
	w.Header().Set("Cache-Control", "private")
	// force type to text/vtt
	w.Header().Set("Content-Type", "text/vtt")

	// serve vtt file directly
	if sub == nil {
		http.ServeContent(w, r, file.Name, file.ModTime, fd)
		return 0, nil
	}

	// convert others to vtt and serve from buffer
	var buf = &bytes.Buffer{}
	err = sub.WriteToWebVTT(buf)
	if err != nil {
		return http.StatusInternalServerError, err
	}
	http.ServeContent(w, r, file.Name, file.ModTime, bytes.NewReader(buf.Bytes()))
	return 0, nil
}

func normalizeSRTLineBreaks(content []byte) []byte {
	return srtLineBreakTag.ReplaceAll(content, []byte("\n"))
}
