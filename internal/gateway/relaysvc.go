// SPDX-License-Identifier: AGPL-3.0-only

package gateway

import (
	"encoding/json"
	"fmt"
	"net"
	"time"
)

// The relay service is the privilege boundary for upstream delivery. It runs as
// a dedicated relay user that alone can read the upstream credential; the git
// user (which receives dev/agent pushes and runs the post-receive hook) cannot.
// The hook hands a credential-free job - repo + accepted ref updates - to the
// service over a local Unix-domain socket and blocks for the result, so the
// pusher still gets immediate relay-failure feedback while git never touches
// the credential. The service calls Relay(), which refuses any rev that does
// not match the gated repo's current state, so a forged or replayed job cannot
// make the service push un-gated content.

// relayRequest is the credential-free job the git-side hook sends. The service
// looks up the repo's upstream + credential itself (Resolve) - the wire carries
// no secret, only what to relay.
//
// Op selects what the service does: "" relays Refs; "ping" answers OK;
// "set-credential" stores Credential as the repo's push token, readable by
// the relay user alone (hardened token mode), the one request that carries
// a secret and only inward; "fetch" mirrors the upstream into a staging repo
// the dashboard imports from, so Sync works without the dashboard reading the
// token; "fetch-done" removes that staging repo.
type relayRequest struct {
	Op         string      `json:"op,omitempty"`
	Repo       string      `json:"repo"`
	Refs       []RefUpdate `json:"refs,omitempty"`
	Credential string      `json:"credential,omitempty"`
}

// relayResponse is the result returned to the hook. Error is already
// credential-redacted by Relay(); it reaches the pusher's terminal.
type relayResponse struct {
	OK    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
	Path  string `json:"path,omitempty"` // fetch: the staging repo to import from
}

// RelayService accepts relay jobs on a Unix socket and performs the upstream
// push. It holds the credential indirectly via Resolve; callers (the hook) do
// not.
type RelayService struct {
	// Resolve maps a logical repo name to its bare-repo dir, upstream URL, and
	// credential. In production it reads the repo's gateway.toml (readable only
	// by the relay user); in tests it is a stub. A non-nil error rejects the job
	// without revealing why beyond the repo name.
	Resolve func(repo string) (bareDir, upstreamURL, cred string, err error)
	// SetCredential stores a repo's push token owner-only; nil refuses
	// set-credential.
	SetCredential func(repo, cred string) error
	// Fetch mirrors the repo's upstream into a staging repo and returns its
	// path; Done removes it. Nil refuses fetch.
	Fetch     func(repo string) (string, error)
	FetchDone func(repo string) error
}

// Serve accepts and handles one job per connection until ln is closed. Each
// connection carries one JSON request and receives one JSON response.
func (s *RelayService) Serve(ln net.Listener) error {
	for {
		conn, err := ln.Accept()
		if err != nil {
			return err
		}
		go s.handle(conn)
	}
}

func (s *RelayService) handle(conn net.Conn) {
	defer conn.Close()
	var req relayRequest
	if err := json.NewDecoder(conn).Decode(&req); err != nil {
		writeResp(conn, relayResponse{Error: "relay: malformed request"})
		return
	}
	writeResp(conn, s.run(req))
}

// run resolves the repo and relays its accepted refs. Kept separate from the
// connection handling so it is unit-testable and so no credential ever enters a
// response (Resolve errors name only the repo; Relay errors are pre-redacted).
func (s *RelayService) run(req relayRequest) relayResponse {
	switch req.Op {
	case "":
	case "ping":
		return relayResponse{OK: true}
	case "set-credential":
		if s.SetCredential == nil {
			return relayResponse{Error: "relay: this service does not store credentials"}
		}
		if err := s.SetCredential(req.Repo, req.Credential); err != nil {
			return relayResponse{Error: redactCred(err.Error(), req.Credential)}
		}
		return relayResponse{OK: true}
	case "fetch":
		if s.Fetch == nil {
			return relayResponse{Error: "relay: this service does not fetch"}
		}
		p, err := s.Fetch(req.Repo)
		if err != nil {
			return relayResponse{Error: err.Error()}
		}
		return relayResponse{OK: true, Path: p}
	case "fetch-done":
		if s.FetchDone == nil {
			return relayResponse{Error: "relay: this service does not fetch"}
		}
		if err := s.FetchDone(req.Repo); err != nil {
			return relayResponse{Error: err.Error()}
		}
		return relayResponse{OK: true}
	default:
		return relayResponse{Error: fmt.Sprintf("relay: unknown request %q", req.Op)}
	}
	bareDir, url, cred, err := s.Resolve(req.Repo)
	if err != nil {
		return relayResponse{Error: fmt.Sprintf("relay: cannot resolve repo %q", req.Repo)}
	}
	if err := Relay(url, cred, bareDir, req.Refs); err != nil {
		return relayResponse{Error: err.Error()}
	}
	return relayResponse{OK: true}
}

func writeResp(conn net.Conn, r relayResponse) {
	_ = json.NewEncoder(conn).Encode(r)
}

// NewRepoResolver builds the production Resolve for a RelayService running on
// the gateway: a repo name maps to its symlink-safe, root-confined bare dir
// (resolveRepoBare), its upstream URL (gateway.toml), and its credential (the
// per-repo credential file, group-readable to the gateway group). Tests inject
// their own Resolve instead.
func NewRepoResolver(reposRoot, policyRoot string) func(repo string) (string, string, string, error) {
	return func(repo string) (string, string, string, error) {
		bareDir, err := resolveRepoBare(reposRoot, repo)
		if err != nil {
			return "", "", "", err
		}
		pol, err := (FilePolicyStore{Root: policyRoot}).Load(repo)
		if err != nil {
			return "", "", "", fmt.Errorf("load policy: %w", err)
		}
		cred, err := (FileCredentialStore{Root: policyRoot}).Load(repo)
		if err != nil {
			return "", "", "", fmt.Errorf("load credential: %w", err)
		}
		return bareDir, pol.UpstreamURL, cred, nil
	}
}

// RelayViaSocket is the git-side client: it hands a credential-free relay job to
// the service at socketPath and blocks for the result. Used by the post-receive
// hook so the relay runs under the relay user, not git. Returns the (redacted)
// relay error on failure so the pusher still sees why a relay failed.
func RelayViaSocket(socketPath, repo string, refs []RefUpdate) error {
	_, err := relayCall(socketPath, relayRequest{Repo: repo, Refs: refs})
	return err
}

// relayCall sends one request to the relay service and returns its reply.
func relayCall(socketPath string, req relayRequest) (relayResponse, error) {
	conn, err := net.DialTimeout("unix", socketPath, 5*time.Second)
	if err != nil {
		return relayResponse{}, fmt.Errorf("relay service unreachable at %s: %w", socketPath, err)
	}
	defer conn.Close()
	if err := json.NewEncoder(conn).Encode(req); err != nil {
		return relayResponse{}, fmt.Errorf("relay request send failed: %w", err)
	}
	var resp relayResponse
	if err := json.NewDecoder(conn).Decode(&resp); err != nil {
		return relayResponse{}, fmt.Errorf("relay service gave no response: %w", err)
	}
	if !resp.OK {
		return resp, fmt.Errorf("%s", resp.Error)
	}
	return resp, nil
}

// RelayPing reports whether a relay service answers at socketPath.
func RelayPing(socketPath string) error {
	_, err := relayCall(socketPath, relayRequest{Op: "ping"})
	return err
}

// RelaySetCredential hands a push token to the relay service, which stores it
// readable by the relay user alone.
func RelaySetCredential(socketPath, repo, cred string) error {
	_, err := relayCall(socketPath, relayRequest{Op: "set-credential", Repo: repo, Credential: cred})
	return err
}

// RelayFetch asks the relay service to mirror the repo's upstream into a
// staging repo and returns its path; RelayFetchDone removes it.
func RelayFetch(socketPath, repo string) (string, error) {
	resp, err := relayCall(socketPath, relayRequest{Op: "fetch", Repo: repo})
	return resp.Path, err
}

func RelayFetchDone(socketPath, repo string) error {
	_, err := relayCall(socketPath, relayRequest{Op: "fetch-done", Repo: repo})
	return err
}
