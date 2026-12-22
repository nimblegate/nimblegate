// SPDX-License-Identifier: AGPL-3.0-only

package commands

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"html/template"
	"io"
	"net"
	"os"
	"strconv"
	"strings"

	"nimblegate/internal/gateway"
	"nimblegate/internal/gwicons"
	"nimblegate/internal/version"
)

// defaultAuthorizedKeysPath is the keys file doctor reads when no flag names
// one: the container and bare metal put it in different places, so the install
// profile answers rather than a constant that is right for one shape. Read-only
// - the dashboard's own write path is set by its flag, not by this.
func defaultAuthorizedKeysPath() string {
	return gateway.ResolveInstallProfile().AuthorizedKeys
}

// publicSSHPort reads the published gate port the deploy path declares: compose
// sets it from the same variable it publishes, the bare-metal dashboard unit
// states 22. The gateway cannot infer this - a container probe sees sshd's
// internal port, not the publish mapping. 0 when unset or out of range, which
// leaves doctor to fall back to the probed port.
func publicSSHPort() int {
	n, err := strconv.Atoi(os.Getenv("NIMBLEGATE_PUBLIC_SSH_PORT"))
	if err != nil || n < 1 || n > 65535 {
		return 0
	}
	return n
}

func gatewayDoctor(args []string) int {
	fs := flag.NewFlagSet("gateway doctor", flag.ExitOnError)
	policyRoot := fs.String("policy-root", "/srv/gateway/cfg", "per-repo config dir root")
	reposRoot := fs.String("repos-root", "/srv/gateway/repos", "bare-repo root")
	authKeys := fs.String("ssh-authorized-keys", defaultAuthorizedKeysPath(), "path to the SSH authorized_keys file")
	repo := fs.String("repo", "", "limit per-repo checks to a single repo")
	offline := fs.Bool("offline", false, "skip network checks (SSH gate dial + upstream auth)")
	jsonOut := fs.Bool("json", false, "emit the report as JSON")
	host := fs.String("host", "", "gateway reachable host for connect URLs (default: placeholder)")
	gatePort := fs.Int("gate-port", 0, "SSH gate port to probe (0 = probe 2222 then 22)")
	pushPort := fs.Int("push-port", publicSSHPort(), "port a dev box pushes to, for the connect URLs (0 = the port the probe reached, else 2222)")
	_ = fs.Parse(args)

	var gatePorts []int
	if *gatePort != 0 {
		gatePorts = []int{*gatePort}
	}
	rep := gateway.RunDoctor(gateway.DoctorConfig{
		PolicyRoot:         *policyRoot,
		ReposRoot:          *reposRoot,
		AuthorizedKeysPath: *authKeys,
		Host:               *host,
		Version:            version.Resolved(),
		RepoFilter:         *repo,
		Offline:            *offline,
		GatePorts:          gatePorts,
		PushPort:           *pushPort,
	})

	if *jsonOut {
		b, err := json.MarshalIndent(rep, "", "  ")
		if err != nil {
			fmt.Fprintf(os.Stderr, "gateway doctor: %v\n", err)
			return 1
		}
		fmt.Println(string(b))
	} else {
		renderDoctorText(os.Stdout, rep)
	}
	if rep.HasFail {
		return 1
	}
	return 0
}

func renderDoctorText(w io.Writer, rep gateway.DoctorReport) {
	fmt.Fprintln(w, "Gateway diagnostics")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "Global")
	for _, c := range rep.Checks {
		if c.Repo == "" {
			printDoctorLine(w, c)
		}
	}
	for _, name := range doctorRepoOrder(rep) {
		fmt.Fprintf(w, "\nRepo: %s\n", name)
		for _, c := range rep.Checks {
			if c.Repo == name {
				printDoctorLine(w, c)
			}
		}
	}
	if len(rep.Keys) > 0 {
		fmt.Fprintln(w, "\nAuthorized keys")
		for _, k := range rep.Keys {
			label := k.Comment
			if label == "" {
				label = "(no label)"
			}
			fmt.Fprintf(w, "  %s  %s  %s\n", k.Fingerprint, k.Type, label)
		}
	}
	for _, rc := range rep.Repos {
		fmt.Fprintf(w, "\nConnect a dev machine / agent - %s\n", rc.Name)
		for i, step := range doctorConnectSteps(rc) {
			fmt.Fprintf(w, "  %d. %s\n", i+1, step.Note)
			for _, cmd := range step.Cmds {
				fmt.Fprintf(w, "       %s\n", cmd)
			}
		}
	}
}

func printDoctorLine(w io.Writer, c gateway.DoctorCheck) {
	fmt.Fprintf(w, "[%s] %s - %s\n", c.Status, c.Name, c.Reason)
	if c.Fix != "" {
		fmt.Fprintf(w, "      fix: %s\n", c.Fix)
	}
}

func doctorRepoOrder(rep gateway.DoctorReport) []string {
	var order []string
	seen := map[string]bool{}
	for _, c := range rep.Checks {
		if c.Repo == "" || seen[c.Repo] {
			continue
		}
		seen[c.Repo] = true
		order = append(order, c.Repo)
	}
	return order
}

// doctorConnectStep is one copy-paste onboarding step: a note line plus zero or
// more shell commands to run on the dev machine.
type doctorConnectStep struct {
	Note string
	Cmds []string
}

// pointOriginNote keys off the URL rather than the surface rendering it: the
// same steps are printed by the CLI, where there is no dashboard whose address
// could be the one shown.
func pointOriginNote(pushURL string) string {
	if strings.Contains(pushURL, "<host>") {
		return "Point origin at the gateway, substituting <host> with the address your dev box reaches it on:"
	}
	return "Point origin at the gateway:"
}

// doctorConnectSteps builds the onboarding steps around the push URL the
// doctor engine resolved from the declared or probed gate port. Taking the URL
// rather than rebuilding it keeps one source for the port.
func doctorConnectSteps(rc gateway.DoctorRepoConn) []doctorConnectStep {
	pushURL := rc.PushURL
	steps := []doctorConnectStep{
		{
			Note: "On your dev machine, print your key + fingerprint (your key may not be the default; `ls ~/.ssh/*.pub` to find it, or `ssh-keygen -t ed25519` to create one):",
			Cmds: []string{"cat ~/.ssh/id_ed25519.pub", "ssh-keygen -lf ~/.ssh/id_ed25519.pub"},
		},
		{
			Note: "Compare that fingerprint to the authorized keys above. Not listed? Add it at /ssh-keys.",
		},
		{
			Note: pointOriginNote(pushURL),
			Cmds: []string{"git remote set-url origin " + pushURL},
		},
		{
			Note: "Confirm auth + repo from your dev machine:",
			Cmds: []string{"git ls-remote " + pushURL},
		},
	}
	if rc.UpstreamCheck != "" {
		note := "Compare with the upstream, on the gateway - its HEAD line should show the same SHA as the one above:"
		if rc.UpstreamAsksCred {
			note += " (git asks for the repo's credential for this http(s) upstream)"
		}
		steps = append(steps, doctorConnectStep{Note: note, Cmds: []string{rc.UpstreamCheck}})
	}
	return steps
}

// healthTabStrip renders the Status / Diagnostics sub-tab strip for /health,
// mirroring settingsTabStrip.
func healthTabStrip(active, repo string) string {
	repoArg := ""
	if repo != "" {
		repoArg = "&amp;repo=" + repo
	}
	cls := func(t string) string {
		if t == active {
			return ` class="active"`
		}
		return ""
	}
	return `<nav class="gw-tabs gw-health-tabs">
<a href="/health?tab=status` + repoArg + `"` + cls("status") + `>Status</a>
<a href="/health?tab=diagnostics` + repoArg + `"` + cls("diagnostics") + `>Diagnostics</a>
</nav>`
}

type doctorCheckVM struct {
	Class  string
	Icon   string
	Name   string
	Reason string
	Fix    string
}

type doctorRepoVM struct {
	Name   string
	Checks []doctorCheckVM
	Conn   bool
	Steps  []doctorConnectStep
}

type doctorPageVM struct {
	Global []doctorCheckVM
	Repos  []doctorRepoVM
	Keys   []gateway.DoctorKey
	Online bool
	Repo   string // top-bar selection carried into the live-checks link
}

func doctorStatusClassIcon(s gateway.DoctorStatus) (string, string) {
	switch s {
	case gateway.DoctorOK:
		return "gw-doc-ok", "ok"
	case gateway.DoctorWarn:
		return "gw-doc-warn", "warn"
	case gateway.DoctorFail:
		return "gw-doc-fail", "reject"
	default:
		return "gw-doc-info", "pending"
	}
}

// renderHealthDiagnostics runs the doctor engine and renders the /health
// Diagnostics tab body. rawHost is r.Host (port stripped here). The live
// connectivity checks (SSH gate dial + upstream auth) run only when online is
// set, so a normal page view stays fast and never hangs on a slow upstream.
// renderHealthDiagnostics runs the doctor checks; a non-empty repo (the top
// bar's selection) limits the per-repo checks to it, gateway-wide ones stay.
func renderHealthDiagnostics(policyRoot, reposRoot, sshKeysPath, rawHost string, online bool, repo string) template.HTML {
	if sshKeysPath == "" {
		sshKeysPath = defaultAuthorizedKeysPath()
	}
	rep := gateway.RunDoctor(gateway.DoctorConfig{
		PolicyRoot:         policyRoot,
		ReposRoot:          reposRoot,
		AuthorizedKeysPath: sshKeysPath,
		Host:               hostNoPort(rawHost),
		Version:            version.Resolved(),
		Offline:            !online,
		PushPort:           publicSSHPort(),
		RepoFilter:         repo,
	})

	vm := doctorPageVM{Keys: rep.Keys, Online: online, Repo: repo}
	for _, c := range rep.Checks {
		if c.Repo != "" {
			continue
		}
		cl, ic := doctorStatusClassIcon(c.Status)
		vm.Global = append(vm.Global, doctorCheckVM{Class: cl, Icon: ic, Name: c.Name, Reason: c.Reason, Fix: c.Fix})
	}
	conn := map[string]gateway.DoctorRepoConn{}
	for _, rc := range rep.Repos {
		conn[rc.Name] = rc
	}
	for _, name := range doctorRepoOrder(rep) {
		rv := doctorRepoVM{Name: name}
		for _, c := range rep.Checks {
			if c.Repo != name {
				continue
			}
			cl, ic := doctorStatusClassIcon(c.Status)
			rv.Checks = append(rv.Checks, doctorCheckVM{Class: cl, Icon: ic, Name: c.Name, Reason: c.Reason, Fix: c.Fix})
		}
		if rc, ok := conn[name]; ok && rc.PushURL != "" {
			rv.Conn = true
			rv.Steps = doctorConnectSteps(rc)
		}
		vm.Repos = append(vm.Repos, rv)
	}

	var buf bytes.Buffer
	if err := doctorTmpl.Execute(&buf, vm); err != nil {
		return template.HTML("<p class=\"sub\">diagnostics render error</p>")
	}
	return template.HTML(buf.String())
}

func hostNoPort(h string) string {
	if host, _, err := net.SplitHostPort(h); err == nil {
		return host
	}
	return h
}

var doctorTmpl = template.Must(template.New("doctor").Funcs(template.FuncMap{"icon": gwicons.HTML, "dstat": doctorRowStatus}).Parse(`
{{define "drow"}}<div class="gw-hcheck gw-hcheck-{{dstat .Class}}"><span class="gw-hcheck-ic">{{icon .Icon}}</span><span class="gw-hcheck-nm">{{.Name}}</span><span class="gw-hcheck-dt">{{.Reason}}{{if .Fix}}<code class="gw-hcheck-line gw-hcheck-fix">{{.Fix}}</code>{{end}}</span><span></span></div>{{end}}
<div class="gw-callout gw-callout-info gw-ov-gap"><div class="gw-grow">Read-only preflight: gateway-wide checks, per-repo policy, and how to connect a dev machine. Nothing here changes state.
{{if .Online}}<div class="gw-muted">Live connectivity checks ran (SSH gate dial and upstream auth).</div>{{else}}<div class="gw-muted">Config-only view, for speed. Live checks dial the SSH gate and test upstream auth; they can take a few seconds per repo.</div>{{end}}</div>{{if not .Online}}<a class="gw-btn gw-btn-sm" href="/health?tab=diagnostics&amp;online=1{{if .Repo}}&amp;repo={{.Repo}}{{end}}">Run live checks</a>{{end}}</div>
<div class="gw-panel gw-ov-gap"><div class="gw-panel-head"><h2>Gateway</h2><span class="gw-spacer"></span>{{if .Keys}}<button type="button" class="gw-btn gw-btn-sm gw-btn-ghost" popovertarget="gw-doc-keys">Authorized keys ({{len .Keys}})</button>{{else}}<a class="gw-btn gw-btn-sm" href="/ssh-keys">No authorized keys: add one</a>{{end}}</div>
{{range .Global}}{{template "drow" .}}{{end}}</div>
{{if .Keys}}<div class="gw-pop" popover id="gw-doc-keys"><div class="gw-pop-head"><b>Authorized keys</b><span class="gw-spacer"></span><a href="/ssh-keys">Manage</a></div><div class="gw-pop-body"><ul class="gw-pop-keys">{{range .Keys}}<li><code>{{.Fingerprint}}</code> <span class="gw-tag">{{.Type}}</span> {{if .Comment}}{{.Comment}}{{else}}<span class="gw-faint">no label</span>{{end}}</li>{{end}}</ul></div></div>{{end}}
{{range .Repos}}
<div class="gw-panel gw-ov-gap"><div class="gw-panel-head"><h2>{{.Name}}</h2><span class="gw-muted">repo</span></div>
{{range .Checks}}{{template "drow" .}}{{end}}
{{if .Conn}}<details class="gw-conn"><summary>Connect a dev machine / agent</summary>
<ol class="gw-conn-steps">
{{range .Steps}}<li>{{.Note}}{{range .Cmds}}<pre>{{.}}</pre>{{end}}</li>
{{end}}</ol>
</details>{{end}}
</div>
{{end}}
`))

// doctorRowStatus maps a doctor check class to the shared check-row status.
func doctorRowStatus(class string) string {
	switch class {
	case "gw-doc-ok":
		return "ok"
	case "gw-doc-warn":
		return "warn"
	case "gw-doc-fail":
		return "fail"
	}
	return "off"
}
