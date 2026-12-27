package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/spf13/cobra"

	"github.com/multica-ai/multica/server/internal/cli"
)

var apiCmd = &cobra.Command{
	Use:   "api <method> <path>",
	Short: "Call a Multica API endpoint with your current login",
	Long: `Send one request to the configured server with the current profile,
workspace and token, and print the response.

The server applies the same access checks as for any other client. The path
must start with /api/ and may carry a query string. Redirects are not followed.
Every method other than GET asks first, because some POST routes delete data;
pass --yes to skip the prompt (required when the body comes from stdin).
Inside an agent run only GET is allowed; use the named commands to make changes.

Prefer a named command when one exists.`,
	Example: `  $ multica api GET /api/runtimes
  $ multica api GET '/api/issues?limit=5'
  $ multica api PATCH /api/issues/<id> --field title='New title' --yes
  $ echo '{"enabled":false}' | multica api PUT <path> --input - --yes`,
	Args: exactArgs(2),
	RunE: runAPI,
}

func init() { addAPIFlags(apiCmd) }

func addAPIFlags(cmd *cobra.Command) {
	cmd.Flags().String("input", "", "Read the JSON request body from a file, or - for stdin")
	cmd.Flags().StringArray("field", nil, "Add a string field to the JSON request body as key=value (repeatable; use --input for other types)")
	cmd.Flags().BoolP("yes", "y", false, "Send a write request without asking")
}

// apiPathPattern is deliberately narrow: no percent escapes, backslashes or
// semicolons, so no server or proxy can read the path as something else.
var apiPathPattern = regexp.MustCompile(`^/api/[A-Za-z0-9._~@:,+=/-]*$`)

func validateAPIPath(raw string) error {
	path, query, _ := strings.Cut(raw, "?")
	if !apiPathPattern.MatchString(path) {
		return fmt.Errorf("invalid path: it must start with /api/ on the configured server, without a host or encoded characters")
	}
	for i, segment := range strings.Split(path[1:], "/") {
		if segment == "." || segment == ".." || (segment == "" && i < strings.Count(path, "/")-1) {
			return fmt.Errorf("invalid path: empty, %q and %q segments are not allowed", ".", "..")
		}
	}
	if strings.ContainsFunc(query, func(r rune) bool { return r == '#' || unicode.IsSpace(r) || unicode.IsControl(r) }) {
		return fmt.Errorf("invalid path: the query string must not contain spaces or #; percent-encode them")
	}
	return nil
}

func runAPI(cmd *cobra.Command, args []string) error {
	method, path := strings.ToUpper(args[0]), args[1]
	if !slices.Contains([]string{http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete}, method) {
		return fmt.Errorf("unsupported method: use GET, POST, PUT, PATCH or DELETE")
	}
	if err := validateAPIPath(path); err != nil {
		return err
	}
	agentRun := inDaemonManagedExecutionContext() || strings.HasPrefix(resolveToken(cmd), cli.TaskTokenPrefix)
	if method != http.MethodGet && agentRun {
		return fmt.Errorf("multica api allows only GET inside an agent run; use the named command for this change%s", daemonPortOnlyContextHint())
	}
	if method == http.MethodGet && (cmd.Flags().Changed("input") || cmd.Flags().Changed("field")) {
		return fmt.Errorf("GET takes no request body; put parameters in the path's query string")
	}
	body, err := apiRequestBody(cmd)
	if err != nil {
		return err
	}
	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}
	if yes, _ := cmd.Flags().GetBool("yes"); method != http.MethodGet && !yes {
		fmt.Fprintf(os.Stderr, "Send %s %s? [y/N] ", method, path)
		var answer string
		fmt.Fscanln(cmd.InOrStdin(), &answer)
		if answer = strings.ToLower(answer); answer != "y" && answer != "yes" {
			return fmt.Errorf("canceled; pass --yes to skip the prompt")
		}
	}

	ctx, cancel := cli.APIContext(cmd.Context())
	defer cancel()
	data, err := client.Raw(ctx, method, path, body)
	if err != nil {
		var httpErr *cli.HTTPError
		if !errors.As(err, &httpErr) {
			return err
		}
		msg := fmt.Sprintf("HTTP %d: %s", httpErr.StatusCode, httpErr.Body)
		switch {
		case httpErr.StatusCode >= 300 && httpErr.StatusCode < 400:
			msg = fmt.Sprintf("HTTP %d: the server redirected this request; redirects are not followed", httpErr.StatusCode)
		case httpErr.StatusCode == http.StatusUnauthorized:
			// Keeps the stop guidance for a rejected task token.
			msg += "\n" + cli.UserMessage(err)
		}
		return cli.WithUserMessage(msg, err)
	}
	return writeAPIResponse(cmd.OutOrStdout(), data)
}

func apiRequestBody(cmd *cobra.Command) ([]byte, error) {
	input, _ := cmd.Flags().GetString("input")
	fields, _ := cmd.Flags().GetStringArray("field")
	hasInput := cmd.Flags().Changed("input")
	switch {
	case hasInput && len(fields) > 0:
		return nil, fmt.Errorf("use either --input or --field, not both")
	case hasInput:
		var data []byte
		var err error
		if input == "-" {
			data, err = io.ReadAll(cmd.InOrStdin())
		} else {
			data, err = os.ReadFile(input)
		}
		if err != nil {
			return nil, fmt.Errorf("read --input: %w", err)
		}
		if !json.Valid(data) {
			return nil, fmt.Errorf("--input is not valid JSON")
		}
		return data, nil
	case len(fields) > 0:
		body := map[string]string{}
		for _, field := range fields {
			key, value, ok := strings.Cut(field, "=")
			if _, seen := body[key]; !ok || key == "" || seen {
				return nil, fmt.Errorf("--field must be key=value with a unique, non-empty key")
			}
			body[key] = value
		}
		return json.Marshal(body)
	}
	return nil, nil
}

// writeAPIResponse indents JSON and passes anything else through untouched.
func writeAPIResponse(w io.Writer, data []byte) error {
	if len(data) == 0 {
		return nil
	}
	var pretty bytes.Buffer
	if json.Indent(&pretty, bytes.TrimSpace(data), "", "  ") == nil {
		pretty.WriteByte('\n')
		data = pretty.Bytes()
	}
	_, err := w.Write(data)
	return err
}
