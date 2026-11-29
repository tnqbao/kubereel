// Package project defines the persisted video workspace domain.
package project

import (
	"errors"
	"fmt"
	"math"
	"regexp"
	"strings"
	"time"
)

var (
	ErrInvalid  = errors.New("invalid workspace input")
	ErrNotFound = errors.New("workspace resource not found")
	ErrConflict = errors.New("workspace changed concurrently or still contains resources")
	idPattern   = regexp.MustCompile(`^[a-f0-9]{32}$`)
)

const MaxScenes = 1000

// Settings is a complete output preset stored with each scene revision.
type Settings struct {
	Width       int    `json:"width"`
	Height      int    `json:"height"`
	FPS         int    `json:"fps"`
	AspectRatio string `json:"aspectRatio"`
}

func DefaultSettings() Settings {
	return Settings{Width: 1280, Height: 720, FPS: 24, AspectRatio: "16:9"}
}

func (s Settings) Validate() error {
	if s.Width < 16 || s.Width > 3840 || s.Height < 16 || s.Height > 3840 || s.Width%2 != 0 || s.Height%2 != 0 || s.FPS < 1 || s.FPS > 60 {
		return fmt.Errorf("%w: resolution must use even dimensions between 16 and 3840, fps between 1 and 60", ErrInvalid)
	}
	ratios := map[string]float64{"16:9": 16.0 / 9, "9:16": 9.0 / 16, "1:1": 1, "4:3": 4.0 / 3, "4:5": 4.0 / 5}
	ratio, ok := ratios[s.AspectRatio]
	if !ok || math.Abs(float64(s.Width)/float64(s.Height)-ratio) > 0.01 {
		return fmt.Errorf("%w: aspectRatio must be supported and match the resolution", ErrInvalid)
	}
	return nil
}

type ProjectSpec struct {
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Settings    Settings `json:"settings"`
}

func (s ProjectSpec) Validate() error {
	if !validName(s.Name) || len(s.Description) > 4096 {
		return fmt.Errorf("%w: name must contain 1–200 bytes and description at most 4096 bytes", ErrInvalid)
	}
	return s.Settings.Validate()
}

type SceneSpec struct {
	Name            string   `json:"name"`
	AssetIDs        []string `json:"assetIds"`
	Settings        Settings `json:"settings"`
	StartSeconds    float64  `json:"startSeconds"`
	DurationSeconds float64  `json:"durationSeconds"`
}

func (s SceneSpec) Validate() error {
	if !validName(s.Name) || len(s.AssetIDs) > 32 {
		return fmt.Errorf("%w: scene name or asset count", ErrInvalid)
	}
	if math.IsNaN(s.StartSeconds) || math.IsInf(s.StartSeconds, 0) || s.StartSeconds < 0 || s.StartSeconds > 86400 || math.IsNaN(s.DurationSeconds) || math.IsInf(s.DurationSeconds, 0) || s.DurationSeconds < 0 || s.DurationSeconds > 86400 || (s.DurationSeconds > 0 && s.DurationSeconds < 0.1) {
		return fmt.Errorf("%w: scene timing must be finite and within one day", ErrInvalid)
	}
	seen := make(map[string]bool, len(s.AssetIDs))
	for _, id := range s.AssetIDs {
		if !ValidID(id) || seen[id] {
			return fmt.Errorf("%w: asset IDs must be valid and unique", ErrInvalid)
		}
		seen[id] = true
	}
	return s.Settings.Validate()
}

func ValidID(id string) bool { return idPattern.MatchString(id) }
func validName(name string) bool {
	return strings.TrimSpace(name) != "" && len(name) <= 200 && !strings.ContainsRune(name, '\x00')
}

type Project struct {
	ID        string      `json:"id"`
	Spec      ProjectSpec `json:"spec"`
	Version   int64       `json:"version"`
	CreatedAt time.Time   `json:"createdAt"`
	UpdatedAt time.Time   `json:"updatedAt"`
}

type Scene struct {
	ID        string    `json:"id"`
	ProjectID string    `json:"projectId"`
	Position  int       `json:"position"`
	Revision  int64     `json:"revision"`
	Spec      SceneSpec `json:"spec"`
	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
}

type Revision struct {
	Revision  int64     `json:"revision"`
	Spec      SceneSpec `json:"spec"`
	CreatedAt time.Time `json:"createdAt"`
}

type Page struct {
	Items    []Project `json:"items"`
	Continue string    `json:"continue,omitempty"`
}
