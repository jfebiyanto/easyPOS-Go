package storage

import (
	"io"
	"net/http"
	"os"
	"path/filepath"

	"github.com/google/uuid"
)

const maxImageBytes = 2 << 20

var imageTypes = map[string]string{"image/jpeg": "jpg", "image/png": "png", "image/webp": "webp"}

// SaveImage menyimpan file multipart `image` ke root/subdir dengan nama unik dan mengembalikan path relatifnya.
// invalid berisi pesan untuk pengguna bila filenya ditolak; tipe ditentukan dari isi file, bukan nama/header klien.
func SaveImage(w http.ResponseWriter, req *http.Request, root, subdir string) (rel, invalid string, err error) {
	req.Body = http.MaxBytesReader(w, req.Body, maxImageBytes+(64<<10))
	file, _, err := req.FormFile("image")
	if err != nil {
		return "", "Pilih file gambar (JPG, PNG, atau WebP, maksimal 2 MB).", nil
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, maxImageBytes+1))
	if err != nil || len(data) > maxImageBytes {
		return "", "Ukuran gambar maksimal 2 MB.", nil
	}
	ext, ok := imageTypes[http.DetectContentType(data)]
	if !ok {
		return "", "Hanya JPG, PNG, atau WebP.", nil
	}
	n, err := uuid.NewV7()
	if err != nil {
		return "", "", err
	}
	rel = subdir + "/" + n.String() + "." + ext
	full, _ := Join(root, rel)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		return "", "", err
	}
	return rel, "", os.WriteFile(full, data, 0o644)
}
