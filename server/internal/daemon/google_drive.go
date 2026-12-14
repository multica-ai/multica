package daemon

import (
	"archive/tar"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

const driveTransferTimeout = 5 * time.Minute

func driveRunDirectory(task Task) string {
	if task.IssueID == "" {
		return ""
	}
	for _, resource := range task.ProjectResources {
		if resource.ResourceType == "google_drive_folder" {
			id, err := uuid.Parse(task.ID)
			if err == nil {
				return ".multica/drive/" + id.String()
			}
			break
		}
	}
	return ""
}

func driveRunInstructions(directory string) string {
	return "\n\nGoogle Drive project files for this run are in " + directory +
		"/inputs and " + directory + "/upstream when available. Write files to publish to " +
		directory + "/output. Multica publishes those files after a successful run."
}

func (c *Client) driveRequest(ctx context.Context, method, taskID, endpoint string, body io.Reader, length int64) (*http.Response, error) {
	id, err := uuid.Parse(taskID)
	if err != nil {
		return nil, err
	}
	route := "/api/daemon/tasks/" + id.String() + "/google-drive/" + endpoint
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+route, body)
	if err != nil {
		return nil, err
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	c.setIdentityHeaders(req)
	if body != nil {
		req.Header.Set("Content-Type", "application/x-tar")
		req.ContentLength = length
	}
	resp, err := c.bundleClient.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		message, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		resp.Body.Close()
		return nil, &requestError{Method: method, Path: route, StatusCode: resp.StatusCode, Body: strings.TrimSpace(string(message))}
	}
	return resp, nil
}

func (c *Client) prepareDriveRun(ctx context.Context, taskID, workDir, relative string) error {
	ctx, cancel := context.WithTimeout(ctx, driveTransferTimeout)
	defer cancel()
	root, err := os.OpenRoot(workDir)
	if err != nil {
		return err
	}
	defer root.Close()
	if err := root.MkdirAll(relative, 0700); err != nil {
		return err
	}
	runRoot, err := root.OpenRoot(relative)
	if err != nil {
		return err
	}
	defer runRoot.Close()

	var resp *http.Response
	for {
		resp, err = c.driveRequest(ctx, http.MethodGet, taskID, "inputs", nil, 0)
		if err == nil {
			break
		}
		var requestErr *requestError
		if !errors.As(err, &requestErr) || requestErr.StatusCode != http.StatusTooEarly {
			return err
		}
		select {
		case <-ctx.Done():
			return errors.New("timed out waiting for the upstream run to publish its Google Drive files")
		case <-time.After(2 * time.Second):
		}
	}
	defer resp.Body.Close()
	for _, name := range []string{"inputs", "upstream"} {
		if err := runRoot.RemoveAll(name); err != nil {
			return err
		}
	}
	if err := unpackDriveInputs(runRoot, io.LimitReader(resp.Body, protocol.GoogleDriveArchiveLimit)); err != nil {
		return err
	}
	return runRoot.MkdirAll("output", 0700)
}

func unpackDriveInputs(root *os.Root, src io.Reader) error {
	reader := tar.NewReader(src)
	seen := make(map[string]bool)
	var total int64
	for {
		header, err := reader.Next()
		if err != nil {
			return fmt.Errorf("Google Drive input archive ended before completion: %w", err)
		}
		if header.Name == protocol.GoogleDriveArchiveEnd {
			if header.Typeflag == tar.TypeReg && header.Size == 0 {
				if _, err := reader.Next(); errors.Is(err, io.EOF) {
					return nil
				}
			}
			return errors.New("invalid Google Drive input archive completion")
		}
		foldedName := strings.ToLower(header.Name)
		if header.Typeflag != tar.TypeReg || !protocol.ValidGoogleDrivePath(header.Name) ||
			(!strings.HasPrefix(header.Name, "inputs/") && !strings.HasPrefix(header.Name, "upstream/")) ||
			seen[foldedName] || header.Size < 0 || header.Size > protocol.GoogleDriveFileLimit ||
			total+header.Size > protocol.GoogleDriveRunLimit || len(seen) >= protocol.GoogleDriveFileCount {
			return errors.New("invalid Google Drive input archive entry")
		}
		name := filepath.FromSlash(header.Name)
		if err := root.MkdirAll(filepath.Dir(name), 0700); err != nil {
			return err
		}
		out, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return err
		}
		hash := sha256.New()
		count, err := io.Copy(io.MultiWriter(out, hash), reader)
		closeErr := out.Close()
		if err := errors.Join(err, closeErr); err != nil {
			return err
		}
		expected := header.PAXRecords[protocol.GoogleDriveSHA256]
		if count != header.Size || (expected != "" && !strings.EqualFold(hex.EncodeToString(hash.Sum(nil)), expected)) {
			return fmt.Errorf("Google Drive input %q failed verification", header.Name)
		}
		seen[foldedName] = true
		total += count
	}
}

func (c *Client) publishDriveRun(ctx context.Context, taskID, workDir, relative string) error {
	root, err := os.OpenRoot(workDir)
	if err != nil {
		return err
	}
	defer root.Close()
	return c.publishDriveRunFromRoot(ctx, taskID, root, relative)
}

func (c *Client) publishDriveRunFromRoot(ctx context.Context, taskID string, root *os.Root, relative string) error {
	ctx, cancel := context.WithTimeout(ctx, driveTransferTimeout)
	defer cancel()
	outputName := path.Join(relative, "output")
	info, err := root.Lstat(outputName)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return errors.New("Google Drive output must be a regular directory")
	}
	output, err := root.OpenRoot(outputName)
	if err != nil {
		return err
	}
	defer output.Close()
	bundle, err := os.CreateTemp("", "multica-google-drive-*.tar")
	if err != nil {
		return err
	}
	defer os.Remove(bundle.Name())
	defer bundle.Close()
	if err := packDriveOutputs(ctx, output, bundle); err != nil {
		return err
	}
	size, err := bundle.Seek(0, io.SeekEnd)
	if err != nil {
		return err
	}
	for attempt := 0; ; attempt++ {
		if _, err := bundle.Seek(0, io.SeekStart); err != nil {
			return err
		}
		// The request must not close the local archive before the next attempt.
		resp, err := c.driveRequest(ctx, http.MethodPost, taskID, "publication", io.LimitReader(bundle, size), size)
		if err == nil {
			resp.Body.Close()
			return nil
		}
		var requestErr *requestError
		retryable := !errors.As(err, &requestErr) || requestErr.StatusCode >= 500
		if attempt >= 2 || !retryable || ctx.Err() != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(time.Duration(attempt+1) * time.Second):
		}
	}
}

func (c *Client) reportDrivePublicationFailure(ctx context.Context, runID string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	_ = c.postJSON(ctx, "/api/daemon/tasks/"+runID+"/google-drive/publication-failure", struct{}{}, nil)
}

func (d *Daemon) pollDrivePublicationRetries(ctx context.Context) {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		for _, runtimeID := range d.allRuntimeIDs() {
			var response struct {
				Available bool                       `json:"available"`
				Retry     *protocol.GoogleDriveRetry `json:"retry"`
			}
			err := d.client.getJSON(ctx, "/api/daemon/runtimes/"+runtimeID+"/google-drive/retry", &response)
			if err != nil {
				var requestErr *requestError
				if errors.As(err, &requestErr) && requestErr.StatusCode == http.StatusNotFound {
					break
				}
				continue
			}
			if !response.Available {
				break
			}
			if response.Retry != nil {
				if err := d.retryDrivePublication(ctx, *response.Retry); err != nil && ctx.Err() == nil {
					d.logger.Warn("Google Drive publication retry failed", "run_id", response.Retry.RunID, "error", err)
					d.client.reportDrivePublicationFailure(ctx, response.Retry.RunID)
				}
				break
			}
		}
	}
}

func (d *Daemon) retryDrivePublication(ctx context.Context, retry protocol.GoogleDriveRetry) error {
	id, err := uuid.Parse(retry.RunID)
	if err != nil {
		return err
	}
	relative, err := filepath.Rel(d.cfg.WorkspacesRoot, retry.WorkDir)
	if err != nil || relative == "." || !filepath.IsLocal(relative) {
		return errors.New("the run's local workdir is no longer available")
	}
	base, err := os.OpenRoot(d.cfg.WorkspacesRoot)
	if err != nil {
		return err
	}
	defer base.Close()
	workDir, err := base.OpenRoot(relative)
	if err != nil {
		return err
	}
	defer workDir.Close()
	return d.client.publishDriveRunFromRoot(ctx, id.String(), workDir, ".multica/drive/"+id.String())
}

func packDriveOutputs(ctx context.Context, output *os.Root, dest io.Writer) error {
	writer := tar.NewWriter(dest)
	seen := make(map[string]bool)
	var total int64
	err := fs.WalkDir(output.FS(), ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if name == "." {
			return nil
		}
		if name == protocol.GoogleDriveArchiveEnd || !protocol.ValidGoogleDrivePath(name) {
			return fmt.Errorf("unsupported Google Drive output path %q", name)
		}
		if entry.IsDir() {
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		foldedName := strings.ToLower(name)
		if seen[foldedName] || !info.Mode().IsRegular() || info.Size() > protocol.GoogleDriveFileLimit ||
			total+info.Size() > protocol.GoogleDriveRunLimit || len(seen) >= protocol.GoogleDriveFileCount {
			return fmt.Errorf("unsupported Google Drive output file %q", name)
		}
		file, err := output.Open(name)
		if err != nil {
			return err
		}
		defer file.Close()
		hash := sha256.New()
		if _, err := io.CopyN(hash, file, info.Size()); err != nil {
			return err
		}
		if _, err := file.Seek(0, io.SeekStart); err != nil {
			return err
		}
		if err := writer.WriteHeader(&tar.Header{
			Name: name, Typeflag: tar.TypeReg, Mode: 0600, Size: info.Size(),
			PAXRecords: map[string]string{protocol.GoogleDriveSHA256: hex.EncodeToString(hash.Sum(nil))},
		}); err != nil {
			return err
		}
		if _, err := io.CopyN(writer, file, info.Size()); err != nil {
			return err
		}
		seen[foldedName] = true
		total += info.Size()
		return nil
	})
	if err != nil {
		return err
	}
	if err := writer.WriteHeader(&tar.Header{Name: protocol.GoogleDriveArchiveEnd, Typeflag: tar.TypeReg, Mode: 0600}); err != nil {
		return err
	}
	return writer.Close()
}
