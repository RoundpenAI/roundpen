package runtime

import (
	"strings"

	"github.com/RoundpenAI/roundpen/internal/config"
)

const EngineDocker = "docker"

// NormalizeEngine returns the supported agent engine or an empty string.
func NormalizeEngine(s string) string {
	if strings.EqualFold(strings.TrimSpace(s), EngineDocker) {
		return EngineDocker
	}
	return ""
}

// EngineOfImage excludes legacy disk-backed instances from Docker adoption.
func EngineOfImage(image string) string {
	if config.IsLegacyDiskImage(image) {
		return ""
	}
	return EngineDocker
}
