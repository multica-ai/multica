package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/multica-ai/multica/server/internal/cli"
)

// remoteLoginFlag selects the copy/paste sign-in for machines whose loopback
// address the browser cannot reach — SSH sessions, containers, cloud VMs
// (MUL-11130). It is the authorization code flow with PKCE (RFC 7636) where
// the user, instead of a redirect, carries the code back to the CLI:
//
//  1. The CLI keeps a random verifier and prints a URL carrying its S256
//     challenge.
//  2. The user opens the URL on any device, signs in, approves, and the page
//     shows a one-time code bound to that challenge.
//  3. The user pastes the code here; the CLI redeems it together with the
//     verifier, so the code is worthless to anyone who sees it but lacks the
//     verifier, which never leaves this process.
const remoteLoginFlag = "remote"

const remoteLoginFlagHelp = "Sign in without a browser on this machine (SSH, containers, cloud VMs): open the printed URL on any device, approve, then paste the code it shows here"

// remoteLoginMaxAttempts bounds how many pasted codes one login accepts. A
// rejected code is not consumed, so retrying a mistyped paste still works.
const remoteLoginMaxAttempts = 3

// addRemoteLoginFlag registers --remote on a command that signs in through
// runAuthLogin. It must run after the command's other login flags are
// registered: --remote replaces the browser callback and the token prompt, so
// it is exclusive with both.
func addRemoteLoginFlag(cmd *cobra.Command) {
	cmd.Flags().Bool(remoteLoginFlag, false, remoteLoginFlagHelp)
	for _, other := range []string{"token", callbackHostFlag} {
		if cmd.Flags().Lookup(other) != nil {
			cmd.MarkFlagsMutuallyExclusive(remoteLoginFlag, other)
		}
	}
}

func remoteLoginRequested(cmd *cobra.Command) bool {
	flag := cmd.Flags().Lookup(remoteLoginFlag)
	return flag != nil && flag.Value.String() == "true"
}

// newPKCEPair returns an RFC 7636 code verifier (32 random bytes, base64url)
// and its S256 challenge.
func newPKCEPair() (verifier, challenge string, err error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", "", fmt.Errorf("generate login verifier: %w", err)
	}
	verifier = base64.RawURLEncoding.EncodeToString(raw)
	sum := sha256.Sum256([]byte(verifier))
	return verifier, base64.RawURLEncoding.EncodeToString(sum[:]), nil
}

func remoteLoginURL(appURL, challenge string) string {
	return appURL + "/cli/authorize?code_challenge=" + url.QueryEscape(challenge)
}

func runAuthLoginRemote(cmd *cobra.Command, in io.Reader) error {
	serverURL := resolveHumanServerURL(cmd)
	appURL := resolveAppURL(cmd)

	verifier, challenge, err := newPKCEPair()
	if err != nil {
		return err
	}

	fmt.Fprintf(os.Stderr, "Open this URL in a browser on any device, sign in, and approve:\n\n  %s\n\n", remoteLoginURL(appURL, challenge))

	client := cli.NewAPIClient(serverURL, "", "")
	reader := bufio.NewReader(in)
	for attempt := 1; ; {
		fmt.Fprint(os.Stderr, "Paste the code shown in the browser: ")
		line, readErr := reader.ReadString('\n')
		code := strings.TrimSpace(line)
		if code == "" {
			if readErr != nil {
				fmt.Fprintln(os.Stderr)
				return fmt.Errorf("no code entered")
			}
			continue
		}

		jwtToken, err := exchangeRemoteLoginCode(client, code, verifier)
		if err == nil {
			return finishBrowserLogin(cmd, serverURL, appURL, jwtToken)
		}
		var httpErr *cli.HTTPError
		if errors.As(err, &httpErr) {
			switch {
			case httpErr.StatusCode == http.StatusBadRequest && attempt < remoteLoginMaxAttempts && readErr == nil:
				attempt++
				fmt.Fprintln(os.Stderr, "That code is invalid or has expired. Check that you copied all of it, or reload the page for a new code.")
				continue
			case httpErr.StatusCode == http.StatusNotFound || httpErr.StatusCode == http.StatusMethodNotAllowed:
				return cli.WithUserMessage("This Multica server does not support `multica login --remote` yet. Update the server, or sign in with `multica login --token`.", err)
			case httpErr.StatusCode == http.StatusBadRequest:
				return cli.WithUserMessage("Sign-in did not complete: the code is invalid or has expired. Run `multica login --remote` again.", err)
			}
		}
		return cli.WithUserMessageUnlessNetwork("Sign-in did not complete: the server did not accept the code. Run `multica login --remote` again.", err)
	}
}

func exchangeRemoteLoginCode(client *cli.APIClient, code, verifier string) (string, error) {
	ctx, cancel := cli.APIContext(context.Background())
	defer cancel()
	var resp struct {
		Token string `json:"token"`
	}
	if err := client.PostJSON(ctx, "/auth/cli-login", map[string]string{
		"code":          code,
		"code_verifier": verifier,
	}, &resp); err != nil {
		return "", err
	}
	if resp.Token == "" {
		return "", fmt.Errorf("server returned no session token")
	}
	return resp.Token, nil
}
