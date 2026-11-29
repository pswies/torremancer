package subtitles

import (
	"encoding/binary"
	"fmt"
	"io"
)

// hashChunk is the size of the head and tail blocks summed by the
// OpenSubtitles hash.
const hashChunk = 64 << 10

// FileHash computes the OpenSubtitles hash of a file of the given size read
// through r: the file size plus the sum, wrapping at 64 bits, of the file's
// first and last 64 KiB read as little-endian uint64 words, written as 16
// lowercase hex digits.
//
// A file smaller than 128 KiB has overlapping head and tail blocks; the
// overlap is summed twice, as in the reference implementation. When the size
// is not a multiple of 8, the bytes after the last whole word of a block are
// ignored, which only happens to the tail block of a file under 64 KiB.
func FileHash(r io.ReaderAt, size int64) (string, error) {
	if size < 0 {
		return "", fmt.Errorf("negative file size %d", size)
	}
	h := uint64(size) //nolint:gosec // size is non-negative
	head := min(size, hashChunk)
	sum, err := sumWords(r, 0, head)
	if err != nil {
		return "", err
	}
	h += sum
	tailStart := max(size-hashChunk, 0)
	sum, err = sumWords(r, tailStart, size-tailStart)
	if err != nil {
		return "", err
	}
	h += sum
	return fmt.Sprintf("%016x", h), nil
}

// sumWords sums the whole little-endian uint64 words in n bytes at off.
func sumWords(r io.ReaderAt, off, n int64) (uint64, error) {
	buf := make([]byte, n)
	read, err := r.ReadAt(buf, off)
	if read < len(buf) {
		if err == nil {
			err = io.ErrUnexpectedEOF
		}
		return 0, fmt.Errorf("reading video for hash: %w", err)
	}
	var sum uint64
	for i := 0; i+8 <= len(buf); i += 8 {
		sum += binary.LittleEndian.Uint64(buf[i:])
	}
	return sum, nil
}
