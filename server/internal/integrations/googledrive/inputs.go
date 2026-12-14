package googledrive

import (
	"archive/tar"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"path"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// RunInputs validates every Drive reference before sending a byte. The
// upstream manifest is the publication committed for this issue and project.
func (s *WorkspaceService) RunInputs(ctx context.Context, scope RunScope) (*Client, []PublishedFile, error) {
	var upstream []PublishedFile
	if scope.UpstreamID.Valid {
		source := scope
		source.RunID = scope.UpstreamID
		publication, err := s.Publication(ctx, source)
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && publication.State != "published") {
			return nil, nil, ErrUpstreamPending
		}
		if err != nil {
			return nil, nil, err
		}
		for _, file := range publication.Files {
			file.Path = "upstream/" + uuid.UUID(source.RunID.Bytes).String() + "/" + file.Path
			upstream = append(upstream, file)
		}
	}
	client, project, err := s.runClient(ctx, scope)
	if err != nil {
		return nil, nil, err
	}
	var inputs *File
	for token := ""; ; {
		files, next, err := client.ListChildren(ctx, project, token)
		if err != nil {
			return nil, nil, err
		}
		for _, file := range files {
			if file.Name != "inputs" || file.MIMEType != folderMIME {
				continue
			}
			if inputs != nil || file.Trashed || !containsParent(file, project.ID) {
				return nil, nil, errors.New("use a single inputs folder inside the Google Drive project folder")
			}
			inputs = &file
		}
		if next == "" {
			break
		}
		token = next
	}
	manifest := append(make([]PublishedFile, 0), upstream...)
	seen := make(map[string]bool)
	var total int64
	check := func(file PublishedFile) error {
		foldedName := strings.ToLower(file.Path)
		if !protocol.ValidGoogleDrivePath(file.Path) || seen[foldedName] ||
			file.Size < 0 || file.Size > protocol.GoogleDriveFileLimit ||
			total+file.Size > protocol.GoogleDriveRunLimit || len(seen) >= protocol.GoogleDriveFileCount {
			return ErrInvalidArchive
		}
		seen[foldedName] = true
		total += file.Size
		return nil
	}
	for _, file := range upstream {
		if err := check(file); err != nil {
			return nil, nil, err
		}
	}
	if inputs == nil {
		return client, manifest, nil
	}
	if err := collectInputs(ctx, client, *inputs, "inputs", &manifest, check, make(map[string]bool)); err != nil {
		return nil, nil, err
	}
	return client, manifest, nil
}

func collectInputs(ctx context.Context, client *Client, folder File, prefix string, manifest *[]PublishedFile, check func(PublishedFile) error, folders map[string]bool) error {
	if folders[folder.ID] || len(folders) >= protocol.GoogleDriveFileCount {
		return ErrInvalidArchive
	}
	folders[folder.ID] = true
	for token := ""; ; {
		children, next, err := client.ListChildren(ctx, folder, token)
		if err != nil {
			return err
		}
		for _, file := range children {
			if file.Trashed || !containsParent(file, folder.ID) ||
				strings.Contains(file.Name, "/") || !protocol.ValidGoogleDrivePath(file.Name) {
				return ErrInvalidArchive
			}
			name := path.Join(prefix, file.Name)
			if !protocol.ValidGoogleDrivePath(name) {
				return ErrInvalidArchive
			}
			if file.MIMEType == folderMIME {
				if err := collectInputs(ctx, client, file, name, manifest, check, folders); err != nil {
					return err
				}
				continue
			}
			if strings.HasPrefix(file.MIMEType, "application/vnd.google-apps.") || !file.Capabilities.CanDownload {
				return fmt.Errorf("Google Drive input %q needs to be a downloadable file", name)
			}
			item := PublishedFile{Path: name, DriveID: file.ID, Size: file.Size, Checksum: file.SHA256}
			if err := check(item); err != nil {
				return err
			}
			*manifest = append(*manifest, item)
		}
		if next == "" {
			return nil
		}
		token = next
	}
}

func WriteRunInputs(ctx context.Context, dest io.Writer, client *Client, manifest []PublishedFile) error {
	writer := tar.NewWriter(dest)
	for _, file := range manifest {
		header := &tar.Header{Name: file.Path, Size: file.Size, Mode: 0600, Typeflag: tar.TypeReg}
		if file.Checksum != "" {
			header.PAXRecords = map[string]string{protocol.GoogleDriveSHA256: file.Checksum}
		}
		if err := writer.WriteHeader(header); err != nil {
			return err
		}
		body, err := client.DownloadBlob(ctx, file.DriveID)
		if err != nil {
			return err
		}
		hash := sha256.New()
		size, err := io.Copy(io.MultiWriter(writer, hash), io.LimitReader(body, file.Size+1))
		body.Close()
		if err != nil {
			return err
		}
		if size != file.Size || (file.Checksum != "" && !strings.EqualFold(hex.EncodeToString(hash.Sum(nil)), file.Checksum)) {
			return fmt.Errorf("Google Drive file %q changed while it was being prepared", file.Path)
		}
	}
	if err := writer.WriteHeader(&tar.Header{Name: protocol.GoogleDriveArchiveEnd, Typeflag: tar.TypeReg, Mode: 0600}); err != nil {
		return err
	}
	return writer.Close()
}
