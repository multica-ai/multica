package lark

import (
	"bytes"
	"context"
	"image"
	"image/jpeg"
	"io"
	"testing"

	"github.com/multica-ai/multica/server/internal/imagemetadata"
)

// A photo's pixel size is read from the bytes as they pass to storage, on the
// streamed and the buffered path, without changing what is stored.
func TestUploadResourceReadsImageSize(t *testing.T) {
	var photo bytes.Buffer
	if err := jpeg.Encode(&photo, image.NewRGBA(image.Rect(0, 0, 900, 1600)), nil); err != nil {
		t.Fatal(err)
	}
	// Camera metadata puts the size well past the first read.
	segment := append([]byte{0xff, 0xe2, 0xff, 0xff}, make([]byte, 0xffff-2)...)
	data := append([]byte{}, photo.Bytes()[:2]...)
	for range 3 {
		data = append(data, segment...)
	}
	data = append(data, photo.Bytes()[2:]...)
	data = append(data, make([]byte, 2*imagemetadata.HeaderBytes)...)

	for name, sizeBytes := range map[string]int64{"streamed": int64(len(data)), "buffered": 0} {
		t.Run(name, func(t *testing.T) {
			storage := &fakeMediaStorage{}
			r := &feishuMediaResolver{storage: storage}
			n, size, err := r.uploadResource(context.Background(), "k", io.NopCloser(bytes.NewReader(data)), sizeBytes, "image/jpeg", "photo.jpg")
			if err != nil || n != int64(len(data)) {
				t.Fatalf("uploaded %d bytes, err %v; want %d", n, err, len(data))
			}
			if size != (imagemetadata.Size{Width: 900, Height: 1600}) {
				t.Fatalf("image size = %+v, want 900x1600", size)
			}
			if len(storage.uploads) != 1 || storage.uploads[0].streamed != (name == "streamed") || !bytes.Equal(storage.uploads[0].data, data) {
				t.Fatal("stored bytes differ from the download")
			}
		})
	}
}
