package protocol

import (
	"crypto/sha256"
	"errors"
	"io/fs"
	"strings"
	"unicode"
)

const (
	WorkerSkillsPath   = "/v1/workers/skills"
	SharedSkillCatalog = "global"
	MaxSkillFileBytes  = 4 << 20
	MaxSkillBytes      = 16 << 20
	MaxSkillFiles      = 1024
	MaxSkillBody       = 28 << 20
)

type SkillFile struct {
	Digest     string `json:"digest"`
	Size       int    `json:"size"`
	Executable bool   `json:"executable,omitempty"`
}

type SkillManifest struct {
	Space    string               `json:"space"`
	Revision int64                `json:"revision"`
	Files    map[string]SkillFile `json:"files"`
}

type SkillChange struct {
	Path string    `json:"path"`
	File SkillFile `json:"file"`
	Data []byte    `json:"data,omitempty"`
}

type SkillUpload struct {
	Space    string        `json:"space"`
	Revision int64         `json:"revision"`
	Changes  []SkillChange `json:"changes"`
}

func SkillDigest(data []byte) string {
	digest := sha256.Sum256(data)
	return Encode(digest[:])
}

func (f SkillFile) Valid() bool {
	return ValidDeviceID(f.Digest) && f.Size >= 0 && f.Size <= MaxSkillFileBytes
}

func (f SkillFile) Matches(data []byte) bool {
	return f.Valid() && len(data) == f.Size && SkillDigest(data) == f.Digest
}

// These entries are local metadata, dependencies, or Worker temporary files.
func IgnoreSkillEntry(name string) bool {
	name = strings.ToLower(name)
	return name == ".git" || name == ".ds_store" || name == "desktop.ini" || name == "thumbs.db" ||
		name == "node_modules" || name == ".env" || strings.HasPrefix(name, ".env.") || strings.HasPrefix(name, ".agenttether-skill-")
}

// A path must have the same interpretation on Windows and macOS.
func ValidSkillPath(name string) bool {
	if name == "." || len(name) > 360 || !fs.ValidPath(name) || strings.ContainsAny(name, `\<>:"|?*`) ||
		strings.IndexFunc(name, unicode.IsControl) != -1 {
		return false
	}
	for _, part := range strings.Split(name, "/") {
		if IgnoreSkillEntry(part) || len(part) > 200 || strings.HasSuffix(part, ".") || strings.HasSuffix(part, " ") {
			return false
		}
		stem, _, _ := strings.Cut(strings.ToUpper(part), ".")
		stem = strings.TrimRight(stem, " ")
		switch stem {
		case "CON", "PRN", "AUX", "NUL", "CONIN$", "CONOUT$":
			return false
		}
		for _, prefix := range []string{"COM", "LPT"} {
			if digit, ok := strings.CutPrefix(stem, prefix); ok && digit != "" && len([]rune(digit)) == 1 && strings.Contains("0123456789¹²³", digit) {
				return false
			}
		}
	}
	return true
}

func ValidateSkillFiles(files map[string]SkillFile) error {
	if len(files) > MaxSkillFiles {
		return errors.New("too many Skill files")
	}
	total := 0
	spellings := make(map[string]string)
	for name, file := range files {
		if !ValidSkillPath(name) || !file.Valid() {
			return errors.New("invalid Skill file or path")
		}
		total += file.Size
		if total > MaxSkillBytes {
			return errors.New("Skill directory exceeds its size limit")
		}
		for prefix := name; prefix != ""; {
			folded := strings.ToLower(prefix)
			if other, ok := spellings[folded]; ok && other != prefix {
				return errors.New("Skill paths differ only in case")
			}
			spellings[folded] = prefix
			slash := strings.LastIndexByte(prefix, '/')
			if slash < 0 {
				break
			}
			prefix = prefix[:slash]
			if _, exists := files[prefix]; exists {
				return errors.New("Skill path is both a file and a directory")
			}
		}
	}
	return nil
}
