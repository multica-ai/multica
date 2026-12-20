package main

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"time"

	"github.com/spf13/cobra"

	"github.com/multica-ai/multica/server/internal/cli"
)

var docAttachmentCmd = &cobra.Command{Use: "attachment", Short: "Upload files owned by a doc"}
var docAttachmentUploadCmd = &cobra.Command{
	Use: "upload <doc-id> <path>", Short: "Upload a local file and print its Markdown reference",
	Args: exactArgs(2), RunE: runDocAttachmentUpload,
}

func init() {
	docAttachmentUploadCmd.Flags().Bool("allow-external-file", false, "Allow a file outside the working directory")
	docAttachmentCmd.AddCommand(docAttachmentUploadCmd)
	docCmd.AddCommand(docAttachmentCmd)
}

func docWriteContext(withFiles bool) (context.Context, context.CancelFunc) {
	if withFiles {
		return context.WithTimeout(context.Background(), cli.AtLeastAPITimeout(time.Minute))
	}
	return cli.APIContext(context.Background())
}

func collectDocAttachments(cmd *cobra.Command) ([]pendingAttachment, error) {
	paths, err := issueAttachmentPaths(cmd)
	if err != nil {
		return nil, err
	}
	return collectLocalAttachments(cmd, paths)
}

func uploadDocAttachments(ctx context.Context, client *cli.APIClient, docID string, pending []pendingAttachment) ([]cli.AttachmentResponse, error) {
	uploaded := make([]cli.AttachmentResponse, 0, len(pending))
	for _, file := range pending {
		att, err := client.UploadDocAttachment(ctx, file.data, file.path, docID)
		if err != nil {
			return uploaded, fmt.Errorf("upload doc file %s: %w", file.path, err)
		}
		att.MarkdownURL = attachmentBodyURL(att)
		if att.Filename == "" {
			att.Filename = filepath.Base(file.path)
		}
		uploaded = append(uploaded, att)
		fmt.Fprintf(os.Stderr, "Uploaded %s\n", file.path)
	}
	return uploaded, nil
}

func docAttachmentContent(content string, pending []pendingAttachment, uploaded []cli.AttachmentResponse) string {
	content = applyAttachmentLinks(os.Stderr, content, "doc content", pending, uploaded)
	return appendAttachmentReferences(content, uploaded)
}

func discardDocDrafts(client *cli.APIClient, uploaded []cli.AttachmentResponse) {
	if len(uploaded) == 0 {
		return
	}
	// An upload timeout may have exhausted the original command deadline.
	ctx, cancel := cli.APIContext(context.Background())
	defer cancel()
	for _, att := range uploaded {
		if err := client.DeleteJSON(ctx, "/api/docs/attachments/"+url.PathEscape(att.ID)); err != nil {
			fmt.Fprintf(os.Stderr, "Could not discard draft attachment %s: %v\n", att.ID, err)
		}
	}
}

func printDocAttachmentRecovery(docID string, uploaded []cli.AttachmentResponse) {
	if len(uploaded) == 0 {
		return
	}
	fmt.Fprintf(os.Stderr, "Files remain attached to doc %s. Reuse these references when retrying the edit:\n", docID)
	for _, att := range uploaded {
		fmt.Fprintln(os.Stderr, attachmentMarkdown(filepath.Base(att.Filename), att.ContentType, attachmentBodyURL(att)))
	}
}

func runDocAttachmentUpload(cmd *cobra.Command, args []string) error {
	pending, err := collectLocalAttachments(cmd, []string{args[1]})
	if err != nil {
		return err
	}
	if len(pending) != 1 {
		return fmt.Errorf("doc attachment upload requires a local file path")
	}
	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}
	ctx, cancel := docWriteContext(true)
	defer cancel()
	id, err := resolveDocRef(ctx, client, args[0], false)
	if err != nil {
		return err
	}
	uploaded, err := uploadDocAttachments(ctx, client, id, pending)
	if err != nil {
		return err
	}
	att := uploaded[0]
	return cli.PrintJSON(os.Stdout, map[string]any{
		"id": att.ID, "doc_id": id, "filename": att.Filename,
		"markdown_url": attachmentBodyURL(att),
		"markdown":     attachmentMarkdown(filepath.Base(att.Filename), att.ContentType, attachmentBodyURL(att)),
	})
}
