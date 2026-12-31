package clamav

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"strings"
	"testing"
	"testing/iotest"
	"time"
)

func scanStream(chunks ...[]byte) []byte {
	stream := []byte("zINSTREAM\x00")
	for _, chunk := range chunks {
		stream = binary.BigEndian.AppendUint32(stream, uint32(len(chunk)))
		stream = append(stream, chunk...)
	}
	return binary.BigEndian.AppendUint32(stream, 0)
}

func TestReadScanStream(t *testing.T) {
	readErr := errors.New("reader failed")
	header := []byte("zINSTREAM\x00")
	chunkHeader := binary.BigEndian.AppendUint32([]byte("zINSTREAM\x00"), 3)
	maximumChunk := bytes.Repeat([]byte("x"), 32*1024)
	for _, tc := range []struct {
		name    string
		reader  io.Reader
		want    []byte
		wantErr error
	}{
		{name: "empty stream", reader: bytes.NewReader(scanStream())},
		{name: "multiple binary chunks", reader: bytes.NewReader(scanStream([]byte("a\x00"), []byte("bc"))), want: []byte("a\x00bc")},
		{name: "fragmented reads", reader: iotest.OneByteReader(bytes.NewReader(scanStream([]byte("bad")))), want: []byte("bad")},
		{name: "maximum chunk", reader: bytes.NewReader(scanStream(maximumChunk)), want: maximumChunk},
		{name: "maximum per chunk not per stream", reader: bytes.NewReader(scanStream(maximumChunk, maximumChunk)), want: bytes.Repeat([]byte("x"), 64*1024)},
		{name: "missing command", reader: strings.NewReader(""), wantErr: io.EOF},
		{name: "truncated command", reader: strings.NewReader("zIN"), wantErr: io.ErrUnexpectedEOF},
		{name: "wrong command", reader: strings.NewReader("xINSTREAM\x00"), wantErr: io.ErrUnexpectedEOF},
		{name: "missing chunk header", reader: bytes.NewReader(header), wantErr: io.EOF},
		{name: "truncated chunk header", reader: bytes.NewReader(append([]byte("zINSTREAM\x00"), 0, 0)), wantErr: io.ErrUnexpectedEOF},
		{name: "oversized chunk", reader: bytes.NewReader(binary.BigEndian.AppendUint32([]byte("zINSTREAM\x00"), 32*1024+1)), wantErr: io.ErrUnexpectedEOF},
		{name: "truncated chunk body", reader: bytes.NewReader(append(chunkHeader, 'a')), wantErr: io.ErrUnexpectedEOF},
		{name: "missing terminator", reader: bytes.NewReader(append(chunkHeader, 'a', 'b', 'c')), wantErr: io.EOF},
		{name: "command read error", reader: iotest.ErrReader(readErr), wantErr: readErr},
		{name: "chunk header read error", reader: io.MultiReader(bytes.NewReader(header), iotest.ErrReader(readErr)), wantErr: readErr},
		{name: "chunk body read error", reader: io.MultiReader(bytes.NewReader(chunkHeader), iotest.ErrReader(readErr)), wantErr: readErr},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ReadScanStream(tc.reader)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("error = %v, want %v", err, tc.wantErr)
			}
			if !bytes.Equal(got, tc.want) {
				t.Fatalf("decoded content length = %d, want %d; content differs", len(got), len(tc.want))
			}
		})
	}
}

func TestReadScanStreamStopsAtTerminator(t *testing.T) {
	r := bytes.NewReader(append(scanStream([]byte("ok")), []byte("next request")...))
	got, err := ReadScanStream(r)
	if err != nil || string(got) != "ok" {
		t.Fatalf("content = %q, error = %v", got, err)
	}
	remaining, err := io.ReadAll(r)
	if err != nil || string(remaining) != "next request" {
		t.Fatalf("remaining content = %q, error = %v", remaining, err)
	}
}

func TestStartServerResponsesAndCleanup(t *testing.T) {
	var address string
	t.Run("listener lifetime", func(t *testing.T) {
		address = StartServer(t)
		for _, tc := range []struct {
			name    string
			request []byte
			want    string
		}{
			{name: "empty clean", request: scanStream(), want: "stream: OK\x00"},
			{name: "clean", request: scanStream([]byte("ok")), want: "stream: OK\x00"},
			{name: "infected", request: scanStream([]byte("bad")), want: "stream: Test-Signature FOUND\x00"},
			{name: "infected across chunks", request: scanStream([]byte("b"), []byte("ad")), want: "stream: Test-Signature FOUND\x00"},
			{name: "exact signature only", request: scanStream([]byte("bad\n")), want: "stream: OK\x00"},
			{name: "malformed request closes connection", request: []byte("xINSTREAM\x00")},
		} {
			t.Run(tc.name, func(t *testing.T) {
				conn, err := net.DialTimeout("tcp", address, time.Second)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = conn.Close() })
				if err := conn.SetDeadline(time.Now().Add(2 * time.Second)); err != nil {
					t.Fatal(err)
				}
				if _, err := conn.Write(tc.request); err != nil {
					t.Fatal(err)
				}
				response, err := io.ReadAll(conn)
				if err != nil || string(response) != tc.want {
					t.Fatalf("response = %q, error = %v, want %q and EOF", response, err, tc.want)
				}
			})
		}
	})
	conn, err := net.DialTimeout("tcp", address, time.Second)
	if err == nil {
		_ = conn.Close()
		t.Fatal("listener still accepts connections after test cleanup")
	}
}

func TestHandleScanClosedConnection(t *testing.T) {
	server, client := net.Pipe()
	_ = server.Close()
	t.Cleanup(func() { _ = client.Close() })
	// A closed pipe rejects SetDeadline; handleScan must return without reading.
	handleScan(server)
}
