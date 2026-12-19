package protocol

import (
	"crypto/sha256"
	"encoding/json"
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
	Agents   []string             `json:"agents,omitempty"`
	Space    string               `json:"space"`
	Revision int64                `json:"revision"`
	Files    map[string]SkillFile `json:"files"`
	Managed  bool                 `json:"managed,omitempty"`
	Bindings []SkillBinding       `json:"bindings,omitempty"`
	// A read-only Agent must never share a writable checkout. Most Agents
	// use Files. Extra is needed only for divergent modes on one machine.
	Extra map[string]map[string]SkillFile `json:"extra,omitempty"`
}

const (
	SkillSync    = "sync"
	SkillReceive = "receive"
	SkillPinned  = "pinned"
)

type SkillTarget struct {
	Device string `json:"device"`
	Agent  string `json:"agent"`
	Mode   string `json:"mode"`
	Pin    int64  `json:"pin,omitempty"`
	UseHub bool   `json:"useHub,omitempty"`
}

type SkillBinding struct {
	SkillTarget
	Name    string `json:"name"`
	Version int    `json:"version"`
	Slot    string `json:"slot,omitempty"`
}

// Old Workers checkpointed the whole catalog. A fresh folder never has
// this evidence and starts with an empty assignment list.
type SkillEnrollment struct {
	Agents   []string `json:"agents"`
	Revision int64    `json:"revision"`
	Checksum string   `json:"checksum"`
}

func SkillChecksum(files map[string]SkillFile) string {
	data, _ := json.Marshal(files)
	return SkillDigest(data)
}

func ValidSkillName(name string) bool {
	return name != "" && !strings.HasPrefix(name, ".") && !strings.Contains(name, "/") && ValidSkillPath(name+"/SKILL.md") && !strings.EqualFold(name, "agenttether")
}

func SkillName(path string) string {
	name, _, ok := strings.Cut(path, "/")
	if !ok {
		return ""
	}
	return name
}

func SkillFiles(files map[string]SkillFile, name string) map[string]SkillFile {
	out := map[string]SkillFile{}
	for p, f := range files {
		if strings.HasPrefix(p, name+"/") {
			out[p] = f
		}
	}
	return out
}

type SkillChange struct {
	Path string    `json:"path"`
	File SkillFile `json:"file"`
	Data []byte    `json:"data,omitempty"`
}

type SkillUpload struct {
	ConfirmID    string        `json:"confirmId,omitempty"`
	CheckReceipt bool          `json:"checkReceipt,omitempty"`
	Space        string        `json:"space"`
	Revision     int64         `json:"revision"`
	Changes      []SkillChange `json:"changes"`
	ImportID     string        `json:"importId,omitempty"`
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

// PrivateSkillPath excludes local credential and runtime material from
// publication, including explicit archive and local-folder imports.
func PrivateSkillPath(path string) bool {
	for _, part := range strings.Split(strings.ToLower(path), "/") {
		if IgnoreSkillEntry(part) || part == ".ssh" || part == ".aws" || part == ".gnupg" || part == ".npmrc" || part == "credentials" || part == "secrets" || part == "id_rsa" || part == "id_ed25519" || part == "auth.json" || part == "credentials.json" || part == "secrets.json" || strings.HasSuffix(part, ".key") || strings.HasSuffix(part, ".pem") || strings.HasSuffix(part, ".p12") || strings.HasSuffix(part, ".pfx") {
			return true
		}
	}
	return false
}
