package project

import (
	"errors"
	"time"

	"github.com/tnqbao/kubereel/internal/renderer"
)

type Asset struct {
	ID          string             `json:"id"`
	ProjectID   string             `json:"projectId"`
	Name        string             `json:"name"`
	Kind        string             `json:"kind"`
	ContentType string             `json:"contentType"`
	SizeBytes   int64              `json:"sizeBytes"`
	SHA256      string             `json:"sha256"`
	Media       renderer.MediaInfo `json:"media"`
	CreatedAt   time.Time          `json:"createdAt"`
	Key         string             `json:"-"`
	State       string             `json:"-"`
	Lease       string             `json:"-"`
}

type AssetPage struct {
	Items    []Asset `json:"items"`
	Continue string  `json:"continue,omitempty"`
}

var ErrQuota = errors.New("source asset storage quota reached")
