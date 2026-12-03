package docker

import (
	"encoding/binary"
	"strings"
)

// ParseDockerLogs decodes Docker multiplexed stdout/stderr log frames into plain lines,
// falling back to newline splitting when frames do not carry the 8-byte Docker header.
func ParseDockerLogs(data []byte) []string {
	var lines []string
	offset := 0

	for offset < len(data) {
		if offset+8 <= len(data) && (data[offset] == 1 || data[offset] == 2) && data[offset+1] == 0 && data[offset+2] == 0 && data[offset+3] == 0 {
			size := binary.BigEndian.Uint32(data[offset+4 : offset+8])
			offset += 8
			if offset+int(size) <= len(data) {
				line := strings.TrimRight(string(data[offset:offset+int(size)]), "\n\r")
				if line != "" {
					lines = append(lines, line)
				}
				offset += int(size)
				continue
			}
		}

		end := offset
		for end < len(data) && data[end] != '\n' {
			end++
		}
		line := strings.TrimRight(string(data[offset:end]), "\r")
		if line != "" {
			lines = append(lines, line)
		}
		offset = end + 1
	}

	return lines
}

// ClassifyExitReason determines a human-readable exit reason from container exit code and OOM flag.
func ClassifyExitReason(exitCode int, oomKilled bool) string {
	switch {
	case exitCode == 0:
		return "clean_stop"
	case oomKilled:
		return "oom_killed"
	case exitCode == 137 && !oomKilled:
		return "force_killed"
	case exitCode == 143:
		return "sigterm"
	case exitCode >= 1 && exitCode <= 126:
		return "app_crashed"
	default:
		return "unknown"
	}
}
