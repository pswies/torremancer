package core

import (
	"errors"

	"github.com/pswies/torremancer/internal/torrent"
)

// Errors returned by Service methods, besides those of the engine such as
// torrent.ErrNotFound.
var (
	// ErrInvalid marks bad input; the error's text says what is wrong.
	ErrInvalid = errors.New("invalid input")
	// ErrUnknownResult means no remembered search result has the id.
	ErrUnknownResult = errors.New("no recent search result has this id")
	// ErrNotComplete means the download has not finished.
	ErrNotComplete = errors.New("the download is not complete")
	// ErrNoLanguages means no subtitle language is configured or given.
	ErrNoLanguages = errors.New("no subtitle languages are set")
	// ErrNoVideo means the download has no selected video file to fetch
	// subtitles for.
	ErrNoVideo = errors.New("the download has no video file")
)

// invalidError is bad input, described in a plain sentence.
type invalidError string

func (e invalidError) Error() string { return string(e) }

func (invalidError) Is(target error) bool { return target == ErrInvalid }

func invalid(msg string) error { return invalidError(msg) }

// AlreadyPresentError means the download is already in the list.
type AlreadyPresentError struct{ ID torrent.ID }

func (e *AlreadyPresentError) Error() string { return "the download is already in the list" }
