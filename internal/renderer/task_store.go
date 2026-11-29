package renderer

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"time"

	"github.com/tnqbao/kubereel/internal/storage"
)

// taskStore restricts renderer I/O to the immutable snapshot, verifies streamed
// inputs before FFmpeg sees them, and bounds output publication.
type taskStore struct {
	backing   storage.Store
	inputs    map[string]TaskInput
	output    TaskInput
	maxOutput int64
	published bool
}

func newTaskStore(store storage.Store, task TaskSpec) *taskStore {
	scope := &taskStore{backing: store, inputs: make(map[string]TaskInput, len(task.Inputs)), output: TaskInput{Key: task.OutputKey}, maxOutput: task.Limits.OutputBytes}
	for _, item := range task.Inputs {
		scope.inputs[item.Key] = item
	}
	return scope
}

func (s *taskStore) Open(ctx context.Context, key string) (storage.Object, error) {
	input, found := s.inputs[key]
	if !found {
		return nil, storage.ErrInvalidKey
	}
	object, err := s.backing.Open(ctx, key)
	if err != nil {
		return nil, err
	}
	stat, err := object.Stat()
	if err != nil {
		return nil, errors.Join(fmt.Errorf("stat task input: %w", err), object.Close())
	}
	if stat.Size() != input.SizeBytes {
		return nil, errors.Join(ErrIntegrity, object.Close())
	}
	return &verifiedObject{Object: object, expected: input, digest: sha256.New()}, nil
}

func (s *taskStore) Put(ctx context.Context, key string, source io.Reader) error {
	if key != s.output.Key || s.published {
		return storage.ErrInvalidKey
	}
	digest := sha256.New()
	bounded := &outputReader{source: io.TeeReader(source, digest), remaining: s.maxOutput}
	if err := s.backing.Put(ctx, key, bounded); err != nil {
		return err
	}
	if !bounded.eof || bounded.written == 0 {
		return fmt.Errorf("artifact store did not consume the completed output")
	}
	s.output.SizeBytes, s.output.SHA256 = bounded.written, hex.EncodeToString(digest.Sum(nil))
	s.published = true
	return nil
}

func (s *taskStore) Delete(context.Context, string) error { return storage.ErrInvalidKey }
func (s *taskStore) DeleteExpired(context.Context, string, time.Time, time.Time) (bool, error) {
	return false, storage.ErrInvalidKey
}

type verifiedObject struct {
	storage.Object
	expected TaskInput
	digest   hash.Hash
	read     int64
	failed   bool
}

func (o *verifiedObject) Read(data []byte) (int, error) {
	if o.failed {
		return 0, ErrIntegrity
	}
	if int64(len(data)) > o.expected.SizeBytes-o.read+1 {
		data = data[:o.expected.SizeBytes-o.read+1]
	}
	n, err := o.Object.Read(data)
	o.read += int64(n)
	_, _ = o.digest.Write(data[:n])
	if o.read > o.expected.SizeBytes {
		o.failed = true
		return n, ErrIntegrity
	}
	return n, err
}

// Staging is sequential; arbitrary seeking would invalidate streamed integrity checks.
func (o *verifiedObject) Seek(int64, int) (int64, error) { return 0, storage.ErrInvalidKey }
func (o *verifiedObject) Close() error {
	err := o.Object.Close()
	if o.failed || o.read != o.expected.SizeBytes || hex.EncodeToString(o.digest.Sum(nil)) != o.expected.SHA256 {
		return errors.Join(ErrIntegrity, err)
	}
	return err
}

type outputReader struct {
	source             io.Reader
	remaining, written int64
	eof                bool
}

func (r *outputReader) Read(data []byte) (int, error) {
	if r.remaining < 0 {
		return 0, storage.ErrTooLarge
	}
	if int64(len(data)) > r.remaining+1 {
		data = data[:r.remaining+1]
	}
	n, err := r.source.Read(data)
	r.remaining -= int64(n)
	r.written += int64(n)
	r.eof = errors.Is(err, io.EOF)
	if r.remaining < 0 {
		return n, storage.ErrTooLarge
	}
	return n, err
}
