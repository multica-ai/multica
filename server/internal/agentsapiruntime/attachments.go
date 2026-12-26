package agentsapiruntime

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"net/http"
	"net/url"
	"path"
	"strings"
)

type attachment struct {
	ID          string `json:"id"`
	Filename    string `json:"filename"`
	ContentType string `json:"content_type"`
	SizeBytes   int64  `json:"size_bytes"`
	DownloadURL string `json:"download_url"`
	// Chat claims only carry IDs and names; resolve metadata before transfer.
	NeedsMetadata bool `json:"-"`
}

const (
	// Bound memory per transfer.
	maxAttachmentFileBytes = 5 << 20
	// One batch supports up to eight images totaling 2 MiB before encoding.
	maxAttachmentImages     = 8
	maxAttachmentImageBytes = 2 << 20
	// Reserve space for the text and envelope in the 4 MiB JSON request.
	maxAttachmentImageEncoded = 3 << 20
	// Limit image dimensions before decoding.
	maxAttachmentImageSide = 8000
	attachmentMountDir     = "/data/attachments/"
)

var imageMediaTypes = map[string]bool{"image/png": true, "image/jpeg": true, "image/webp": true, "image/gif": true}

func (b *Bridge) attachFiles(ctx context.Context, taskAPI *api, heading, mountDir string, attachments []attachment, r *run, p *strings.Builder) error {
	if len(attachments) == 0 {
		return nil
	}
	selfHosted, err := b.remote.isSelfHosted(ctx, r.EnvironmentID)
	if err != nil {
		return fmt.Errorf("select attachment delivery: %w", err)
	}
	if selfHosted {
		fmt.Fprintf(p, "\n%s:\n%s\n", heading, attachmentDownloadInstructions)
	}
	var previews attachmentPreviews
	var mounted, images, skipped []string
	used := map[string]bool{}
	imageBytes, imageEncoded := 0, 0
	for _, a := range attachments {
		if a.NeedsMetadata {
			// Proxy download URLs expire after 60 seconds. Fetch each URL only
			// after the preceding attachment's download and upload have finished.
			var current attachment
			err := taskAPI.call(ctx, http.MethodGet, "/api/attachments/"+url.PathEscape(a.ID), nil, &current)
			var missing *apiError
			if errors.As(err, &missing) && missing.Status == http.StatusNotFound {
				skipped = append(skipped, attachmentName(a, used)+" (deleted)")
				continue
			}
			if selfHosted && errors.As(err, &missing) && missing.Status == http.StatusForbidden {
				skipped = append(skipped, attachmentName(a, used)+" (permission denied)")
				continue
			}
			if err != nil {
				return fmt.Errorf("read chat attachment %s: %w", a.Filename, err)
			}
			if current.ID != a.ID {
				return fmt.Errorf("unexpected identity for chat attachment %q", a.Filename)
			}
			a = current
		}
		if selfHosted {
			file := SteerAttachment{ID: a.ID, Filename: a.Filename, ContentType: a.ContentType, SizeBytes: a.SizeBytes}
			file.Open = func(ctx context.Context) (io.ReadCloser, error) {
				data, err := b.downloadAttachment(ctx, taskAPI, a, a.SizeBytes)
				if err != nil {
					return nil, err
				}
				return io.NopCloser(bytes.NewReader(data)), nil
			}
			if err := previews.add(ctx, r.TaskID, file, p); err != nil {
				return err
			}
			continue
		}
		name := attachmentName(a, used)
		mediaType := strings.ToLower(strings.TrimSpace(strings.Split(a.ContentType, ";")[0]))
		switch {
		case imageMediaTypes[mediaType]:
			if len(images) >= maxAttachmentImages {
				skipped = append(skipped, name+" (image count limit reached)")
				continue
			}
			remaining := maxAttachmentImageBytes - imageBytes
			data, err := b.downloadAttachment(ctx, taskAPI, a, int64(remaining))
			if errors.Is(err, errTooLarge) || err == nil && imageEncoded+base64.StdEncoding.EncodedLen(len(data)) > maxAttachmentImageEncoded {
				skipped = append(skipped, name+" (image too large)")
				continue
			}
			if err != nil {
				return err
			}
			width, height, ok := imageSize(mediaType, data)
			if !ok {
				skipped = append(skipped, name+" (unreadable image)")
				continue
			}
			if width > maxAttachmentImageSide || height > maxAttachmentImageSide {
				skipped = append(skipped, fmt.Sprintf("%s (image larger than %d px per side)", name, maxAttachmentImageSide))
				continue
			}
			encoded := base64.StdEncoding.EncodeToString(data)
			imageBytes += len(data)
			imageEncoded += len(encoded)
			// The endpoint accepts data URLs and file IDs only.
			r.Images = append(r.Images, map[string]string{
				"type": "url",
				"url":  "data:" + mediaType + ";base64," + encoded,
			})
			images = append(images, name)
		default:
			data, err := b.downloadAttachment(ctx, taskAPI, a, maxAttachmentFileBytes)
			if errors.Is(err, errTooLarge) {
				skipped = append(skipped, name+" (file too large)")
				continue
			}
			if err != nil {
				return err
			}
			var file struct {
				ID string `json:"id"`
			}
			if err := b.remote.upload(ctx, "/files", name, data, nil, &file); err != nil {
				var rejected *apiError
				if errors.As(err, &rejected) && (rejected.Status == 400 || rejected.Status == 413 || rejected.Status == 415) {
					skipped = append(skipped, name+" (rejected by ContextDB Agents API Files)")
					continue
				}
				return fmt.Errorf("upload attachment %s to ContextDB Agents API: %w", name, err)
			}
			if file.ID == "" {
				return fmt.Errorf("ContextDB Agents API file upload returned no file ID")
			}
			mountPath := mountDir + name
			r.Files = append(r.Files, map[string]any{"type": "file", "file_id": file.ID, "mount_path": mountPath})
			mounted = append(mounted, mountPath)
		}
	}
	if selfHosted {
		r.Previews = previews.blocks
	} else {
		fmt.Fprintf(p, "\n%s:\n", heading)
	}
	for _, m := range mounted {
		fmt.Fprintf(p, "- %s (mounted file)\n", m)
	}
	for _, name := range images {
		fmt.Fprintf(p, "- %s (image attached to this message)\n", name)
	}
	for _, s := range skipped {
		fmt.Fprintf(p, "- %s: not available in this session\n", s)
	}
	return nil
}

// chatAttachments defers metadata reads until each attachment is transferred.
func chatAttachments(claimed []claimedAttachment) []attachment {
	out := make([]attachment, 0, len(claimed))
	for _, c := range claimed {
		out = append(out, attachment{ID: c.ID, Filename: c.Filename, NeedsMetadata: true})
	}
	return out
}

func (b *Bridge) downloadAttachment(ctx context.Context, taskAPI *api, a attachment, limit int64) ([]byte, error) {
	if a.SizeBytes > limit {
		return nil, errTooLarge
	}
	if a.DownloadURL == "" {
		return nil, fmt.Errorf("attachment %s has no download URL", a.Filename)
	}
	data, err := taskAPI.download(ctx, a.DownloadURL, limit)
	if err != nil && !errors.Is(err, errTooLarge) {
		return nil, fmt.Errorf("download attachment %s: %w", a.Filename, err)
	}
	return data, err
}

// attachmentName returns a unique, path-free file name for the mount path.
func attachmentName(a attachment, used map[string]bool) string {
	name := strings.Map(func(r rune) rune {
		if r == '/' || r == '\\' || r < 0x20 {
			return '_'
		}
		return r
	}, strings.TrimSpace(a.Filename))
	if name == "" || name == "." || name == ".." {
		name = "attachment"
	}
	if len(name) > 200 {
		name = name[len(name)-200:]
	}
	unique := name
	for i := 2; used[unique]; i++ {
		ext := path.Ext(name)
		unique = fmt.Sprintf("%s-%d%s", strings.TrimSuffix(name, ext), i, ext)
	}
	used[unique] = true
	return unique
}

// imageSize reads the pixel dimensions from the image header. The standard
// library has no WebP decoder, so WebP headers are parsed directly.
func imageSize(mediaType string, data []byte) (int, int, bool) {
	if mediaType != "image/webp" {
		cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
		return cfg.Width, cfg.Height, err == nil && mediaType == "image/"+format
	}
	if len(data) < 30 || string(data[0:4]) != "RIFF" || string(data[8:12]) != "WEBP" {
		return 0, 0, false
	}
	switch string(data[12:16]) {
	case "VP8 ":
		if data[23] != 0x9d || data[24] != 0x01 || data[25] != 0x2a {
			return 0, 0, false
		}
		return int(binary.LittleEndian.Uint16(data[26:28]) & 0x3fff), int(binary.LittleEndian.Uint16(data[28:30]) & 0x3fff), true
	case "VP8L":
		if data[20] != 0x2f {
			return 0, 0, false
		}
		bits := binary.LittleEndian.Uint32(data[21:25])
		return int(bits&0x3fff) + 1, int(bits>>14&0x3fff) + 1, true
	case "VP8X":
		width := int(data[24]) | int(data[25])<<8 | int(data[26])<<16
		height := int(data[27]) | int(data[28])<<8 | int(data[29])<<16
		return width + 1, height + 1, true
	}
	return 0, 0, false
}
