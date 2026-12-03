// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0

package gateway

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"net"
	"reflect"
	"strings"
	"testing"
	"time"
)

// kexInitPacket builds an unencrypted SSH binary packet carrying a KEXINIT
// whose first name-list is kex.
func kexInitPacket(kex string) []byte {
	var payload bytes.Buffer
	payload.WriteByte(20)
	payload.Write(make([]byte, 16))
	for _, l := range []string{kex, "ssh-ed25519", "aes128-ctr"} {
		_ = binary.Write(&payload, binary.BigEndian, uint32(len(l)))
		payload.WriteString(l)
	}
	pad := 8 - (5+payload.Len())%8
	if pad < 4 {
		pad += 8
	}
	var pkt bytes.Buffer
	_ = binary.Write(&pkt, binary.BigEndian, uint32(1+payload.Len()+pad))
	pkt.WriteByte(byte(pad))
	pkt.Write(payload.Bytes())
	pkt.Write(make([]byte, pad))
	return pkt.Bytes()
}

func TestReadKexInit(t *testing.T) {
	kex := "mlkem768x25519-sha256,curve25519-sha256,ext-info-s,kex-strict-s-v00@openssh.com"
	in := append([]byte("hello before version\r\nSSH-2.0-OpenSSH_10.3\r\n"), kexInitPacket(kex)...)
	got, err := readKexInit(bufio.NewReader(bytes.NewReader(in)))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(got, ",") != kex {
		t.Fatalf("got %v", got)
	}
	if c := ClassicKex(got); !reflect.DeepEqual(c, []string{"curve25519-sha256"}) {
		t.Errorf("ClassicKex = %v, want only curve25519-sha256 (markers are not exchanges)", c)
	}
}

func TestReadKexInitRejectsGarbage(t *testing.T) {
	for name, in := range map[string][]byte{
		"no version":  []byte("HTTP/1.1 400 Bad Request\r\n"),
		"huge packet": append([]byte("SSH-2.0-x\r\n"), 0x7f, 0, 0, 0, 4),
		"not kexinit": append([]byte("SSH-2.0-x\r\n"), 0, 0, 0, 12, 4, 21, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0),
	} {
		if _, err := readKexInit(bufio.NewReader(bytes.NewReader(in))); err == nil {
			t.Errorf("%s: want error", name)
		}
	}
}

func TestProbeSSHKexOverTCP(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		_, _ = c.Write([]byte("SSH-2.0-OpenSSH_10.3\r\n"))
		_, _ = c.Write(kexInitPacket(strings.Join(PQKex, ",")))
		_, _ = bufio.NewReader(c).ReadString('\n')
	}()
	got, err := ProbeSSHKex(ln.Addr().String(), 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, PQKex) || len(ClassicKex(got)) != 0 {
		t.Fatalf("got %v", got)
	}
}

func TestSupportedPQKex(t *testing.T) {
	ubuntu2404 := []string{"curve25519-sha256", "sntrup761x25519-sha512@openssh.com", "diffie-hellman-group14-sha256"}
	if got := SupportedPQKex(ubuntu2404); !reflect.DeepEqual(got, []string{"sntrup761x25519-sha512@openssh.com"}) {
		t.Errorf("OpenSSH 9.6: got %v", got)
	}
	if got := SupportedPQKex([]string{"curve25519-sha256"}); got != nil {
		t.Errorf("no PQ support: got %v", got)
	}
}
