// Package executor runs individual workflow steps inside worker containers.
package executor

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/tnqbao/kubereel/internal/mock"
	"github.com/tnqbao/kubereel/internal/storage"
)

const (
	ProviderMock = "mock"

	maxRequestBytes = 1 << 20
)

// StepRequest describes the persisted JSON input for a worker step Job.
type StepRequest struct {
	Provider string `json:"provider,omitempty"`
	Type     string `json:"type,omitempty"`
	Prompt   string `json:"prompt"`
}

// Execute runs the requested provider step and publishes its output artifact.
func Execute(ctx context.Context, artifacts storage.Store, inputKey, outputKey string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if artifacts == nil {
		return fmt.Errorf("artifact storage is required")
	}

	raw, err := readBoundedRequest(ctx, artifacts, inputKey)
	if err != nil {
		return err
	}

	req, err := decodeStepRequest(raw)
	if err != nil {
		return err
	}

	switch req.Provider {
	case "", ProviderMock:
		return mock.Execute(ctx, artifacts, inputKey, outputKey)
	default:
		return fmt.Errorf("unsupported step provider %q", req.Provider)
	}
}

// ValidateImageArtifact checks an SVG or raster (PNG/JPEG/WebP) image artifact in storage.
func ValidateImageArtifact(ctx context.Context, artifacts storage.Store, key string) error {
	if strings.HasSuffix(key, ".svg") {
		return mock.ValidateSVG(ctx, artifacts, key)
	}

	object, err := artifacts.Open(ctx, key)
	if err != nil {
		return fmt.Errorf("open image artifact: %w", err)
	}
	defer object.Close()

	var header [12]byte
	n, err := io.ReadFull(object, header[:])
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) {
		return fmt.Errorf("read image header: %w", err)
	}

	data := header[:n]
	if isValidRasterHeader(data) {
		return nil
	}

	return fmt.Errorf("invalid raster image artifact")
}

func isValidRasterHeader(data []byte) bool {
	if len(data) >= 8 && bytes.Equal(data[:8], []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}) {
		return true
	}
	if len(data) >= 3 && data[0] == 0xff && data[1] == 0xd8 && data[2] == 0xff {
		return true
	}
	if len(data) >= 12 && bytes.Equal(data[:4], []byte("RIFF")) && bytes.Equal(data[8:12], []byte("WEBP")) {
		return true
	}

	return false
}

func decodeStepRequest(data []byte) (StepRequest, error) {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()

	var req StepRequest
	if err := decoder.Decode(&req); err != nil {
		return StepRequest{}, fmt.Errorf("decode worker request: %w", err)
	}

	var trailing json.RawMessage
	if err := decoder.Decode(&trailing); err != io.EOF {
		return StepRequest{}, fmt.Errorf("decode worker request: unexpected trailing JSON data")
	}

	return req, nil
}

func readBoundedRequest(ctx context.Context, artifacts storage.Store, key string) ([]byte, error) {
	object, err := artifacts.Open(ctx, key)
	if err != nil {
		return nil, fmt.Errorf("open worker request: %w", err)
	}

	data, readErr := io.ReadAll(io.LimitReader(object, maxRequestBytes+1))
	if err := errors.Join(readErr, object.Close()); err != nil {
		return nil, fmt.Errorf("read worker request: %w", err)
	}

	if len(data) > maxRequestBytes {
		return nil, fmt.Errorf("worker request exceeds %d bytes", maxRequestBytes)
	}

	return data, nil
}
