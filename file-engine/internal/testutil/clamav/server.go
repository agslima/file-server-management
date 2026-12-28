// Package clamav provides a loopback INSTREAM server for File Engine tests.
package clamav

import (
	"encoding/binary"
	"io"
	"net"
	"testing"
	"time"
)

// StartServer reports the payload "bad" as infected and all others as clean.
// The listener closes automatically when the test finishes.
func StartServer(tb testing.TB) string {
	tb.Helper()
	ln, err := (&net.ListenConfig{}).Listen(tb.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		tb.Fatalf("listen scanner: %v", err)
	}
	tb.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go handleScan(conn)
		}
	}()
	return ln.Addr().String()
}

func handleScan(conn net.Conn) {
	defer func() { _ = conn.Close() }()
	if err := conn.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		return
	}
	content, err := ReadScanStream(conn)
	if err != nil {
		return
	}
	response := "stream: OK\x00"
	if string(content) == "bad" {
		response = "stream: Test-Signature FOUND\x00"
	}
	_, _ = io.WriteString(conn, response)
}

// ReadScanStream decodes one complete INSTREAM request from a test client.
func ReadScanStream(r io.Reader) ([]byte, error) {
	command := make([]byte, len("zINSTREAM\x00"))
	if _, err := io.ReadFull(r, command); err != nil {
		return nil, err
	}
	if string(command) != "zINSTREAM\x00" {
		return nil, io.ErrUnexpectedEOF
	}
	var content []byte
	for {
		var header [4]byte
		if _, err := io.ReadFull(r, header[:]); err != nil {
			return nil, err
		}
		n := binary.BigEndian.Uint32(header[:])
		if n == 0 {
			return content, nil
		}
		if n > 32*1024 {
			return nil, io.ErrUnexpectedEOF
		}
		buf := make([]byte, n)
		if _, err := io.ReadFull(r, buf); err != nil {
			return nil, err
		}
		content = append(content, buf...)
	}
}
