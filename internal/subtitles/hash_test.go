package subtitles

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
)

func putWord(b []byte, off int, v uint64) { binary.LittleEndian.PutUint64(b[off:], v) }

func TestFileHash(t *testing.T) {
	tests := []struct {
		name string
		data func() []byte
		want string
	}{
		{
			// Only the size contributes.
			name: "128 KiB of zeros",
			data: func() []byte { return make([]byte, 128<<10) },
			want: "0000000000020000",
		},
		{
			// 0x20000 + 1 (first word) + 2 (last word).
			name: "first and last word",
			data: func() []byte {
				b := make([]byte, 128<<10)
				putWord(b, 0, 1)
				putWord(b, len(b)-8, 2)
				return b
			},
			want: "0000000000020003",
		},
		{
			// 256 KiB: the head is 8192 words of 0x0101010101010101 and the
			// tail 8192 words of 0x0202020202020202; the middle is not read.
			// 0x40000 + 0x2020202020202000 + 0x4040404040404000.
			name: "256 KiB with distinct head and tail",
			data: func() []byte {
				b := make([]byte, 256<<10)
				copy(b, bytes.Repeat([]byte{1}, 64<<10))
				copy(b[len(b)-64<<10:], bytes.Repeat([]byte{2}, 64<<10))
				b[100<<10] = 0xff
				return b
			},
			want: "6060606060646000",
		},
		{
			// 0x20000 + 0xffffffffffffffff + 2 wraps to 0x20001.
			name: "sum wraps at 64 bits",
			data: func() []byte {
				b := make([]byte, 128<<10)
				putWord(b, 0, ^uint64(0))
				putWord(b, len(b)-8, 2)
				return b
			},
			want: "0000000000020001",
		},
		{
			// 100 KiB: head is bytes 0-64 KiB, tail is 36-100 KiB. The word
			// at 40 KiB lies in both and counts twice: 102400 + 5 + 5.
			name: "under 128 KiB overlap counts twice",
			data: func() []byte {
				b := make([]byte, 100<<10)
				putWord(b, 40<<10, 5)
				return b
			},
			want: "000000000001900a",
		},
		{
			// 24 bytes: head and tail are the whole file, words 1+2+3 each:
			// 24 + 6 + 6 = 36.
			name: "tiny file",
			data: func() []byte {
				b := make([]byte, 24)
				putWord(b, 0, 1)
				putWord(b, 8, 2)
				putWord(b, 16, 3)
				return b
			},
			want: "0000000000000024",
		},
		{
			// 20 bytes: the four bytes after the last whole word are
			// ignored: 20 + (1+2) + (1+2) = 26.
			name: "tiny file with partial word",
			data: func() []byte {
				b := make([]byte, 20)
				putWord(b, 0, 1)
				putWord(b, 8, 2)
				copy(b[16:], []byte{9, 9, 9, 9})
				return b
			},
			want: "000000000000001a",
		},
		{
			name: "empty file",
			data: func() []byte { return nil },
			want: "0000000000000000",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			data := tt.data()
			path := filepath.Join(t.TempDir(), "video.mkv")
			if err := os.WriteFile(path, data, 0o600); err != nil {
				t.Fatal(err)
			}
			f, err := os.Open(path)
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			got, err := FileHash(f, int64(len(data)))
			if err != nil {
				t.Fatal(err)
			}
			if got != tt.want {
				t.Errorf("FileHash = %s, want %s", got, tt.want)
			}
		})
	}
}

func TestFileHashShortRead(t *testing.T) {
	if _, err := FileHash(bytes.NewReader(make([]byte, 1000)), 200<<10); err == nil {
		t.Fatal("want an error when the file is shorter than its stated size")
	}
	if _, err := FileHash(bytes.NewReader(nil), -1); err == nil {
		t.Fatal("want an error for a negative size")
	}
}
