package dingtalk

import (
	"fmt"
	"net/http"
	"path"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/multica-ai/multica/server/internal/integrations/channel"
)

const (
	maxStoredFilenameBytes  = 200
	maxKeptExtensionBytes   = 20
	octetStreamContentType  = "application/octet-stream"
	sniffedOggContainerType = "application/ogg"
)

// dingtalkExtensionTypes maps a lowercase file extension to a content type.
// DingTalk's object storage serves every file as application/octet-stream, so
// the name is the primary signal. The table is explicit, and the standard
// library lookup is not consulted, so the result does not depend on the
// host's MIME database.
var dingtalkExtensionTypes = map[string]string{
	".pdf":  "application/pdf",
	".doc":  "application/msword",
	".docx": "application/vnd.openxmlformats-officedocument.wordprocessingml.document",
	".xls":  "application/vnd.ms-excel",
	".xlsx": "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet",
	".ppt":  "application/vnd.ms-powerpoint",
	".pptx": "application/vnd.openxmlformats-officedocument.presentationml.presentation",
	".txt":  "text/plain",
	".log":  "text/plain",
	".md":   "text/markdown",
	".csv":  "text/csv",
	".json": "application/json",
	".xml":  "application/xml",
	".html": "text/html",
	".htm":  "text/html",
	".zip":  "application/zip",
	".png":  "image/png",
	".jpg":  "image/jpeg",
	".jpeg": "image/jpeg",
	".gif":  "image/gif",
	".webp": "image/webp",
	".bmp":  "image/bmp",
	".svg":  "image/svg+xml",
	".mp3":  "audio/mpeg",
	".m4a":  "audio/mp4",
	".wav":  "audio/wav",
	".ogg":  "audio/ogg",
	".amr":  "audio/amr",
	".mp4":  "video/mp4",
	".mov":  "video/quicktime",
}

// dingtalkTypeExtensions gives generated file names their extension.
var dingtalkTypeExtensions = map[string]string{
	"image/png":       ".png",
	"image/jpeg":      ".jpg",
	"image/gif":       ".gif",
	"image/webp":      ".webp",
	"image/bmp":       ".bmp",
	"audio/ogg":       ".ogg",
	"audio/mpeg":      ".mp3",
	"audio/amr":       ".amr",
	"video/mp4":       ".mp4",
	"application/pdf": ".pdf",
	"text/plain":      ".txt",
}

// cleanDingTalkFilename reduces a provider-supplied name to a safe base name:
// valid UTF-8, no directory part, no control or format runes (the latter
// include bidirectional overrides), bounded length. It returns "" when nothing
// usable is left.
func cleanDingTalkFilename(name string) string {
	name = strings.ToValidUTF8(name, "")
	name = path.Base(strings.ReplaceAll(name, `\`, "/"))
	name = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return -1
		}
		return r
	}, name)
	name = strings.TrimSpace(name)
	switch name {
	case "", ".", "..", "/":
		return ""
	}
	if len(name) <= maxStoredFilenameBytes {
		return name
	}
	ext := path.Ext(name)
	if len(ext) > maxKeptExtensionBytes || len(ext) == len(name) {
		ext = ""
	}
	stem := name[:len(name)-len(ext)]
	cut := maxStoredFilenameBytes - len(ext)
	for cut > 0 && !utf8.RuneStart(stem[cut]) {
		cut--
	}
	return strings.TrimSpace(stem[:cut]) + ext
}

// sniffContentType returns the detected type of data without parameters.
func sniffContentType(data []byte) string {
	if len(data) > 512 {
		data = data[:512]
	}
	return stripContentTypeParams(http.DetectContentType(data))
}

func stripContentTypeParams(contentType string) string {
	if semi := strings.IndexByte(contentType, ';'); semi >= 0 {
		contentType = contentType[:semi]
	}
	return strings.ToLower(strings.TrimSpace(contentType))
}

// dingtalkMediaContentType decides the stored content type of a downloaded
// resource. It returns false only for an image that is not an accepted image
// format; every other kind is stored whatever its type, because attachments
// that are not safe to render are already served as downloads.
func dingtalkMediaContentType(res dingtalkMediaResource, data []byte, responseType string) (string, bool) {
	sniffed := sniffContentType(data)
	responseType = stripContentTypeParams(responseType)
	switch res.kind() {
	case channel.MsgTypeFile:
		if contentType, ok := dingtalkExtensionTypes[strings.ToLower(path.Ext(res.Name))]; ok {
			return contentType, true
		}
		if sniffed != "" && sniffed != octetStreamContentType {
			return sniffed, true
		}
		return octetStreamContentType, true
	case channel.MsgTypeAudio:
		switch {
		case strings.HasPrefix(responseType, "audio/"):
			return responseType, true
		case sniffed == sniffedOggContainerType:
			return "audio/ogg", true
		case strings.HasPrefix(sniffed, "audio/"):
			return sniffed, true
		}
		return octetStreamContentType, true
	case channel.MsgTypeVideo:
		switch {
		case strings.HasPrefix(responseType, "video/"):
			return responseType, true
		case strings.HasPrefix(sniffed, "video/"):
			return sniffed, true
		}
		return octetStreamContentType, true
	default:
		_, ok := allowedImageTypes[sniffed]
		return sniffed, ok
	}
}

// dingtalkMediaFilename names the stored object: the sender's own name for a
// file, a generated one otherwise. index is the resource's position in the
// message.
func dingtalkMediaFilename(res dingtalkMediaResource, index int, contentType string) string {
	ext := dingtalkTypeExtensions[contentType]
	switch res.kind() {
	case channel.MsgTypeFile:
		if res.Name != "" {
			return res.Name
		}
		return fmt.Sprintf("dingtalk-file-%d%s", index+1, ext)
	case channel.MsgTypeAudio:
		return fmt.Sprintf("dingtalk-voice-%d%s", index+1, ext)
	case channel.MsgTypeVideo:
		return fmt.Sprintf("dingtalk-video-%d%s", index+1, ext)
	default:
		return fmt.Sprintf("dingtalk-image-%d%s", index+1, ext)
	}
}
