package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/multica-ai/multica/server/internal/agentquestion"
	"github.com/multica-ai/multica/server/internal/cli"
	"github.com/multica-ai/multica/server/internal/fieldlimit"
)

// Agent questions (MUL-7067). `issue question ask` posts a comment that the
// app draws as a card: each question with clickable options and an optional
// written answer. It is the one way every runtime asks a person for a
// decision, so it does not depend on any provider's own question tool.

var issueQuestionCmd = &cobra.Command{
	Use:   "question",
	Short: "Ask the people on an issue for a decision",
}

var issueQuestionAskCmd = &cobra.Command{
	Use:   "ask <issue-id>",
	Short: "Post a question card people answer with a click",
	Long: "Post a question card on an issue. People answer it by choosing options, or by writing their own answer, " +
		"and submit the whole card at once. Their answer is posted as a reply under the question and starts your next run, " +
		"naming each question and the chosen option ids. They may leave questions unanswered: go with your recommended option " +
		"or your own judgment on those and say what you chose, but an unanswered question is not approval.\n\n" +
		"A posted question is your reply for its thread: after it succeeds, end your turn — in a run that answers several " +
		"threads, once every thread has its reply. Do not post another comment in that thread, change the issue status, " +
		"wait for the answer, or continue on a guessed answer.\n\n" +
		"--file is a UTF-8 JSON file inside the current working directory:\n\n" +
		"  {\n" +
		"    \"questions\": [\n" +
		"      {\n" +
		"        \"id\": \"scope\",\n" +
		"        \"type\": \"single\",\n" +
		"        \"title\": \"Which orders should the export include?\",\n" +
		"        \"description\": \"The current filter matches 128 orders; all orders are 36,420.\",\n" +
		"        \"options\": [\n" +
		"          {\"id\": \"filtered\", \"label\": \"Current filter\", \"description\": \"Downloads right away\", \"recommended\": true},\n" +
		"          {\"id\": \"all\", \"label\": \"All orders\", \"description\": \"Built in the background\"}\n" +
		"        ],\n" +
		"        \"allow_other\": true\n" +
		"      }\n" +
		"    ]\n" +
		"  }\n\n" +
		fmt.Sprintf("Rules: 1 to %d questions per card; each has an id unique on the card, a title, type \"single\" (default) or \"multiple\", "+
			"and %d to %d options, each with an id unique within its question and a label (keep labels distinct so answers read clearly). "+
			"An id is 1 to %d ASCII letters, digits, '_', '.' or '-', starting with a letter or digit. "+
			"\"recommended\" marks an option you suggest (at most one for a single-choice question). "+
			"\"allow_other\" (default true) offers a written answer.\n\n",
			agentquestion.MaxQuestions, agentquestion.MinOptions, agentquestion.MaxOptions, agentquestion.MaxIDLen) +
		"Put any explanation shown above the card in --content-file, and attach its screenshots and files here with --attachment " +
		"instead of posting them in a separate comment first: the inbox opens at the question. Ask under the same --parent your reply in that thread would use: " +
		"a comment-triggered run asks under its trigger comment, or, when it answers several threads, under the --parent listed for that thread.",
	Args: exactArgs(1),
	RunE: runIssueQuestionAsk,
}

func init() {
	issueCmd.AddCommand(issueQuestionCmd)
	issueQuestionCmd.AddCommand(issueQuestionAskCmd)

	f := issueQuestionAskCmd.Flags()
	f.String("file", "", "UTF-8 JSON file with the questions (see the format above). The path must be inside the current working directory unless --allow-external-file is set.")
	f.String("content", "", "Text shown above the card (use --content-file for multi-line text)")
	f.Bool("content-stdin", false, "Read the text shown above the card from stdin")
	f.String("content-file", "", "Read the text shown above the card from a UTF-8 file inside the current working directory")
	f.StringArray("attachment", nil, "File path to attach (one literal path per flag; repeat --attachment for multiple files). To show an image at a specific spot, reference the same path in the text (e.g. ![shot](./a.png)); that link is rewritten to the uploaded file before posting")
	f.Bool("allow-external-file", false, "Allow --file / --content-file / --attachment to read a path outside the current working directory (MUL-4252).")
	f.String("parent", "", "Comment ID to ask under. A comment-triggered agent run asks under its trigger comment, or under the --parent listed for the thread when it answers several")
	f.Bool("replace-pending", false, "On success replace earlier unconfirmed plain replies to this parent in the current agent run")
	f.String("idempotency-key", "", "Key that makes resending this question safe. Inside an agent run the CLI derives one from the run, issue, parent, text, questions and attachments")
	f.String("output", "json", "Output format: table or json")
}

func runIssueQuestionAsk(cmd *cobra.Command, args []string) error {
	filePath, _ := cmd.Flags().GetString("file")
	if strings.TrimSpace(filePath) == "" {
		return errors.New("--file is required: a JSON file with the questions (see `multica issue question ask --help`)")
	}
	payload, err := readQuestionFile(cmd, filePath)
	if err != nil {
		return err
	}
	text, _, err := resolveTextFlag(cmd, "content")
	if err != nil {
		return err
	}
	payload.Text = text
	// The same rules the server applies, so a bad file fails here with the
	// field that needs fixing instead of as an HTTP 400.
	normalized, err := agentquestion.Normalize(payload)
	if err != nil {
		return fmt.Errorf("invalid question: %w", err)
	}
	var tooLong *fieldlimit.TooLongError
	if errors.As(fieldlimit.CheckCommentContent(agentquestion.RenderQuestion(normalized), ""), &tooLong) {
		return fmt.Errorf("question comment is %d characters, over the %d-character limit; shorten the text above the card", tooLong.Actual, tooLong.Max)
	}
	attachments, err := issueAttachmentPaths(cmd)
	if err != nil {
		return err
	}
	if err := guardLocalPathLinks(previewAttachmentLinks(text, attachments), "question text",
		"Attach the file with `--attachment <path>` (repeatable); a link or image whose target is that same path is rewritten to the uploaded file and renders in place. Otherwise drop the link."); err != nil {
		return err
	}

	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}
	timeout := cli.APITimeout()
	if len(attachments) > 0 {
		timeout = cli.AtLeastAPITimeout(60 * time.Second)
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	issueRef, err := resolveIssueRef(ctx, client, args[0])
	if err != nil {
		return fmt.Errorf("resolve issue: %w", err)
	}
	pending, err := collectLocalAttachments(cmd, attachments)
	if err != nil {
		return err
	}
	parentID, _ := cmd.Flags().GetString("parent")
	idempotencyKey, _ := cmd.Flags().GetString("idempotency-key")
	idempotencyKey = strings.TrimSpace(idempotencyKey)
	if idempotencyKey == "" && client.TaskID != "" {
		idempotencyKey = deriveQuestionIdempotencyKey(client.TaskID, issueRef.ID, parentID, normalized, pending)
	}
	if idempotencyKey != "" && len(pending) > 0 {
		// As in `comment add`: a rerun of a question that already landed must
		// not upload its files again.
		if saved, ok := lookupIdempotentComment(ctx, client, issueRef.ID, parentID, idempotencyKey); ok {
			if saved["question"] != nil {
				confirmIssueReplyReplacement(cmd, client, issueRef.ID, parentID, "")
			}
			return finishIssueQuestionAsk(cmd, issueRef.Display, saved, true)
		}
	}
	content, attachmentIDs, err := uploadCommentAttachments(ctx, client, normalized.Text, "question text", pending)
	if err != nil {
		return err
	}

	body := map[string]any{
		"content": content,
		"question": agentquestion.Payload{
			Questions: normalized.Questions,
		},
	}
	if parentID != "" {
		body["parent_id"] = parentID
	}
	if len(attachmentIDs) > 0 {
		body["attachment_ids"] = attachmentIDs
	}
	var headers map[string]string
	if idempotencyKey != "" {
		headers = map[string]string{"Idempotency-Key": idempotencyKey}
	}
	var result map[string]any
	respHeaders, err := client.PostJSONWithHeaders(ctx, "/api/issues/"+issueRef.ID+"/comments", body, headers, &result)
	if err != nil {
		if idempotencyKey != "" && commentAddDeliveryUncertain(err) {
			fmt.Fprintln(os.Stderr, "The question may have been posted. Rerunning this exact command is safe: the server returns the question already posted instead of posting it twice.")
		}
		return fmt.Errorf("ask question: %w", err)
	}
	if result["question"] != nil {
		confirmIssueReplyReplacement(cmd, client, issueRef.ID, parentID, "")
	}
	return finishIssueQuestionAsk(cmd, issueRef.Display, result, respHeaders.Get("Idempotent-Replayed") == "true")
}

func finishIssueQuestionAsk(cmd *cobra.Command, issueDisplay string, result map[string]any, replayed bool) error {
	if _, ok := result["question"]; !ok {
		// A server without agent questions ignores the field and keeps only
		// the text, which would leave the person without the questions.
		return errors.New("this Multica server does not support questions; post them as a normal comment with `multica issue comment add` instead")
	}

	if replayed {
		fmt.Fprintf(os.Stderr, "Question was already posted to issue %s by an earlier attempt; not posted again.\n", issueDisplay)
	} else {
		fmt.Fprintf(os.Stderr, "Question posted to issue %s.\n", issueDisplay)
	}
	fmt.Fprintln(os.Stderr, questionPostedNextStep)
	// Agents read stdout; the instruction rides along with the result.
	result["next_action"] = questionNextAction

	output, _ := cmd.Flags().GetString("output")
	if output == "table" {
		return nil
	}
	return cli.PrintJSON(os.Stdout, result)
}

// What the agent does after a card is posted. A run that answers several
// threads still owes the threads after this one their replies (MUL-11802),
// so the receipt never says "end your turn now".
const (
	questionPostedNextStep = "This question is your reply for its thread. Reply to any remaining threads this run lists, in order, then end your turn: the answer starts your next run."
	questionNextAction     = "reply_remaining_threads_then_end_turn"
)

func readQuestionFile(cmd *cobra.Command, path string) (agentquestion.Payload, error) {
	if err := ensureFileFlagWithinWorkdir(cmd, "file", "questions", path); err != nil {
		return agentquestion.Payload{}, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return agentquestion.Payload{}, fmt.Errorf("read --file: %w", err)
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var p agentquestion.Payload
	if err := dec.Decode(&p); err != nil {
		return agentquestion.Payload{}, fmt.Errorf("parse --file %s: %w (see `multica issue question ask --help` for the format)", path, err)
	}
	return p, nil
}

// deriveQuestionIdempotencyKey names one question inside one agent run, so a
// rerun after a lost response returns the question already posted instead of
// asking twice. Attachments count as they do for a comment, by path and
// content before upload; without any, the key is what it was before questions
// could carry them.
func deriveQuestionIdempotencyKey(taskID, issueID, parentID string, p agentquestion.Payload, attachments []pendingAttachment) string {
	encoded, _ := json.Marshal(struct {
		TaskID      string                `json:"task_id"`
		IssueID     string                `json:"issue_id"`
		ParentID    string                `json:"parent_id"`
		Question    agentquestion.Payload `json:"question"`
		Attachments []attachmentKeyInput  `json:"attachments,omitempty"`
	}{taskID, issueID, parentID, p, attachmentKeyInputs(attachments)})
	sum := sha256.Sum256(encoded)
	return "cli-question-v1:" + hex.EncodeToString(sum[:])
}
