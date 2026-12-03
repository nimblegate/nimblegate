// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0

package gateway

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"time"
)

// PQKex are the hybrid post-quantum key exchanges OpenSSH offers, preferred
// first. ML-KEM arrived in OpenSSH 9.9, sntrup761 in 8.5 (its name without
// the @openssh.com suffix in 9.9).
var PQKex = []string{
	"mlkem768x25519-sha256",
	"sntrup761x25519-sha512",
	"sntrup761x25519-sha512@openssh.com",
}

// IsPQKex reports whether name is a post-quantum key exchange.
func IsPQKex(name string) bool {
	for _, k := range PQKex {
		if k == name {
			return true
		}
	}
	return false
}

// kexMarker reports names that signal protocol extensions, not key exchanges.
func kexMarker(name string) bool {
	return strings.HasPrefix(name, "ext-info-") || strings.HasPrefix(name, "kex-strict-")
}

// ClassicKex returns the offered key exchanges that are not post-quantum.
func ClassicKex(offered []string) []string {
	var out []string
	for _, n := range offered {
		if !IsPQKex(n) && !kexMarker(n) {
			out = append(out, n)
		}
	}
	return out
}

// SupportedPQKex keeps the post-quantum exchanges present in available (the
// output of `ssh -Q kex`), in preference order.
func SupportedPQKex(available []string) []string {
	have := map[string]bool{}
	for _, a := range available {
		have[strings.TrimSpace(a)] = true
	}
	var out []string
	for _, k := range PQKex {
		if have[k] {
			out = append(out, k)
		}
	}
	return out
}

// KexConfigLine is the sshd_config line allowing only names.
func KexConfigLine(names []string) string {
	return "KexAlgorithms " + strings.Join(names, ",")
}

// ProbeSSHKex connects to an SSH server and returns the key exchanges it
// offers, read from its KEXINIT, which is sent before any encryption. It
// stops there: no key exchange, no authentication.
func ProbeSSHKex(addr string, timeout time.Duration) ([]string, error) {
	conn, err := net.DialTimeout("tcp", addr, timeout)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(timeout))
	if _, err := io.WriteString(conn, "SSH-2.0-nimblegate-doctor\r\n"); err != nil {
		return nil, err
	}
	return readKexInit(bufio.NewReader(conn))
}

func readKexInit(r *bufio.Reader) ([]string, error) {
	// RFC 4253 4.2: the server may send other lines before its version line.
	for i := 0; ; i++ {
		line, err := r.ReadString('\n')
		if err != nil {
			return nil, fmt.Errorf("no SSH version line: %w", err)
		}
		if strings.HasPrefix(line, "SSH-") {
			break
		}
		if i > 20 {
			return nil, errors.New("no SSH version line")
		}
	}
	var hdr [5]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return nil, err
	}
	pktLen := binary.BigEndian.Uint32(hdr[:4])
	padLen := uint32(hdr[4])
	if pktLen < 1+padLen+1 || pktLen > 35000 {
		return nil, fmt.Errorf("bad packet length %d", pktLen)
	}
	payload := make([]byte, pktLen-1-padLen)
	if _, err := io.ReadFull(r, payload); err != nil {
		return nil, err
	}
	const msgKexInit = 20
	if payload[0] != msgKexInit || len(payload) < 1+16+4 {
		return nil, errors.New("first packet is not KEXINIT")
	}
	p := payload[1+16:]
	n := binary.BigEndian.Uint32(p[:4])
	if uint32(len(p)-4) < n {
		return nil, errors.New("truncated kex list")
	}
	list := string(p[4 : 4+n])
	if list == "" {
		return nil, nil
	}
	return strings.Split(list, ","), nil
}

// SSHKexStatus is the post-quantum state of an SSH server's key exchange.
type SSHKexStatus struct {
	Probed  bool     // false: the server could not be read
	PQ      []string // post-quantum exchanges offered
	Classic []string // classic exchanges still accepted
}

// PQOnly reports that every offered key exchange is post-quantum.
func (s SSHKexStatus) PQOnly() bool { return s.Probed && len(s.PQ) > 0 && len(s.Classic) == 0 }

// ReadSSHKexStatus probes addr; a failed probe returns Probed false.
func ReadSSHKexStatus(addr string, timeout time.Duration) SSHKexStatus {
	offered, err := ProbeSSHKex(addr, timeout)
	if err != nil {
		return SSHKexStatus{}
	}
	st := SSHKexStatus{Probed: true, Classic: ClassicKex(offered)}
	for _, n := range offered {
		if IsPQKex(n) {
			st.PQ = append(st.PQ, n)
		}
	}
	return st
}

// SSHKexFix says how to allow only post-quantum key exchanges on this
// install shape.
func SSHKexFix(prof InstallProfile) string {
	if prof.Name == ProfileContainer.Name {
		return "update to nimblegate 0.7.11 or later: its image allows only post-quantum key exchange"
	}
	return "sudo nimblegate gateway harden-sshd --apply (writes KexAlgorithms with the post-quantum exchanges this OpenSSH supports), then systemctl restart ssh"
}

// SSHKexCheck is the doctor line for the SSH gate's key exchange.
func SSHKexCheck(addr string, prof InstallProfile) DoctorCheck {
	st := ReadSSHKexStatus(addr, 2*time.Second)
	c := DoctorCheck{Name: "SSH key exchange"}
	switch {
	case !st.Probed:
		c.Status = DoctorInfo
		c.Reason = "could not read the key exchanges sshd offers on " + addr
	case len(st.PQ) == 0:
		c.Status = DoctorWarn
		c.Reason = "no post-quantum key exchange: this OpenSSH is older than 9.0, so recorded sessions could be decrypted later"
		c.Fix = "upgrade OpenSSH to 9.9 or later, then: " + SSHKexFix(prof)
	case len(st.Classic) > 0:
		c.Status = DoctorWarn
		c.Reason = "post-quantum key exchange is offered, but old clients can still connect with a classic one (" + strings.Join(st.Classic, ", ") + ")"
		c.Fix = SSHKexFix(prof)
	default:
		c.Status = DoctorOK
		c.Reason = "post-quantum only (" + strings.Join(st.PQ, ", ") + ")"
	}
	return c
}

// ReadGateKexStatus reads the key-exchange state of the SSH gate on loopback,
// trying the ports doctor tries; declared is the published push port (0 if
// unknown).
func ReadGateKexStatus(declared int, timeout time.Duration) SSHKexStatus {
	for _, p := range defaultGatePorts(declared) {
		if st := ReadSSHKexStatus(fmt.Sprintf("127.0.0.1:%d", p), timeout); st.Probed {
			return st
		}
	}
	return SSHKexStatus{}
}
