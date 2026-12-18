// SPDX-License-Identifier: AGPL-3.0-only

package commands

import (
	"bufio"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"nimblegate/internal/gateway"
)

// gatewayTokens is `nimblegate gateway tokens`: shows each repo's token state,
// or sets a repo's push token, mode and comment token. Tokens are read from
// stdin, never from arguments, so they stay out of shell history and the
// process list.
func gatewayTokens(args []string) int {
	return runGatewayTokens(args, os.Stdin, os.Stdout, os.Stderr)
}

func runGatewayTokens(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("gateway tokens", flag.ContinueOnError)
	fs.SetOutput(stderr)
	policyRoot := fs.String("policy-root", "/srv/gateway/cfg", "per-repo config dir root")
	mode := fs.String("mode", "", "switch the repo to standard or hardened (hardened needs the relay service)")
	pushStdin := fs.Bool("push-token-stdin", false, "read a new push token from stdin")
	commentStdin := fs.Bool("comment-token-stdin", false, "read a comment-only token from stdin")
	removeComment := fs.Bool("remove-comment-token", false, "remove the repo's comment token")
	fs.Usage = func() {
		fmt.Fprintln(stderr, "usage: nimblegate gateway tokens [--policy-root DIR]              show every repo's token state")
		fmt.Fprintln(stderr, "       nimblegate gateway tokens [flags] <repo>                     change one repo")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() == 0 {
		return printTokenState(*policyRoot, stdout)
	}
	if fs.NArg() != 1 || (*pushStdin && *commentStdin) {
		fs.Usage()
		return 2
	}
	repo := fs.Arg(0)
	if !validRepoName(repo) {
		fmt.Fprintf(stderr, "gateway tokens: unknown repo %q\n", repo)
		return 1
	}
	if _, err := os.Stat(filepath.Join(*policyRoot, repo, "gateway.toml")); err != nil {
		fmt.Fprintf(stderr, "gateway tokens: unknown repo %q\n", repo)
		return 1
	}
	u := tokenUpdate{Mode: *mode, RemoveComment: *removeComment}
	if *pushStdin || *commentStdin {
		line, err := bufio.NewReader(stdin).ReadString('\n')
		if err != nil && err != io.EOF {
			fmt.Fprintf(stderr, "gateway tokens: read stdin: %v\n", err)
			return 1
		}
		if *pushStdin {
			u.Push = strings.TrimSpace(line)
		} else {
			u.Comment = strings.TrimSpace(line)
		}
	}
	res, _, err := updateUpstreamTokens(*policyRoot, repo, u)
	if err != nil {
		fmt.Fprintf(stderr, "gateway tokens: %v\n", err)
		return 1
	}
	_ = gateway.AppendEvent(*policyRoot, gateway.Event{Event: "credential-update", Repo: repo, OK: true,
		Payload: map[string]any{"credential_set": res.PushSet, "mode": res.Mode, "comment_set": res.CommentChanged, "via": "cli"}})
	fmt.Fprintf(stdout, "%s: %s mode", repo, res.Mode)
	if res.PushSet {
		fmt.Fprint(stdout, ", push token stored")
	}
	if res.CommentChanged {
		fmt.Fprint(stdout, ", comment token updated")
	}
	fmt.Fprintln(stdout)
	return 0
}

func printTokenState(policyRoot string, w io.Writer) int {
	sock := gateway.RelaySocketPath()
	relay := "not running"
	if gateway.RelayPing(sock) == nil {
		relay = "running"
	}
	fmt.Fprintf(w, "relay service at %s: %s\n", sock, relay)
	for _, repo := range listGatewayRepos(policyRoot) {
		pol, _ := (gateway.FilePolicyStore{Root: policyRoot}).Load(repo)
		state := "not set"
		switch {
		case gateway.IsSSHUpstream(pol.UpstreamURL):
			state = "n/a (SSH upstream)"
		case gateway.IsLocalUpstream(pol.UpstreamURL):
			state = "n/a (local upstream)"
		case gateway.CredentialHeldByRelay(policyRoot, repo, sock):
			state = "hardened"
		default:
			if _, ok := gateway.CredentialUpdatedAt(policyRoot, repo); ok {
				state = "standard"
			}
		}
		comment := "no comment token"
		if c, _ := (gateway.CommentCredentialStore{Root: policyRoot}).Load(repo); c != "" {
			comment = "comment token set"
		}
		fmt.Fprintf(w, "%-30s %-22s %s\n", repo, state, comment)
	}
	return 0
}
