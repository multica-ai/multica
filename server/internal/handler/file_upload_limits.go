package handler

import "net/http"

// ParseMultipartForm spools files above this memory budget to temporary disk.
const uploadFormMemory = 4 << 20

func parseUploadForm(r *http.Request) error {
	return r.ParseMultipartForm(uploadFormMemory)
}
