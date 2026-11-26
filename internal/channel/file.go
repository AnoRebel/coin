package channel

import (
	"bufio"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

// maxRecord bounds one stored line so a corrupt file cannot exhaust memory.
// A message is at most a 64 KiB ciphertext, which is 88 KiB as base64 JSON.
const maxRecord = 256 << 10

// channelFile names the log for one channel. The label may contain any
// printable byte, so the file name is its hex encoding.
func channelFile(dir, channel string) string {
	return filepath.Join(dir, hex.EncodeToString([]byte(channel))+".jsonl")
}

// load rebuilds the in-memory log from dir. A truncated final line is ignored:
// an interrupted append loses only that message.
func (s *Store) load() error {
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".jsonl") {
			continue
		}
		if _, err := hex.DecodeString(strings.TrimSuffix(name, ".jsonl")); err != nil {
			continue
		}
		file, err := os.Open(filepath.Join(s.dir, name))
		if err != nil {
			return err
		}
		scanner := bufio.NewScanner(file)
		scanner.Buffer(make([]byte, 64<<10), maxRecord)
		for scanner.Scan() {
			var m Message
			if err := json.Unmarshal(scanner.Bytes(), &m); err != nil {
				break // a partial write from a crash
			}
			if m.ID == "" || m.Seq == 0 || channelFile(s.dir, m.Channel) != filepath.Join(s.dir, name) {
				continue
			}
			s.logs[m.Channel] = append(s.logs[m.Channel], m)
			s.seen[m.ID] = m
			if m.Seq > s.next[m.Channel] {
				s.next[m.Channel] = m.Seq
			}
		}
		scanErr := scanner.Err()
		file.Close()
		if scanErr != nil {
			return scanErr
		}
	}
	return nil
}

// append writes one message. A crash may lose the message being written but
// never an earlier one.
func (s *Store) append(m Message) error {
	raw, err := json.Marshal(m)
	if err != nil {
		return err
	}
	file, err := os.OpenFile(channelFile(s.dir, m.Channel), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	if _, err := file.Write(append(raw, '\n')); err != nil {
		file.Close()
		return err
	}
	return file.Close()
}

// rewrite replaces one channel file after retention dropped messages. A failed
// rewrite is harmless: expired messages are filtered again on read.
func (s *Store) rewrite(channel string, kept []Message) error {
	temp, err := os.CreateTemp(s.dir, ".tmp-*")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())
	for _, m := range kept {
		raw, err := json.Marshal(m)
		if err != nil {
			temp.Close()
			return err
		}
		if _, err := temp.Write(append(raw, '\n')); err != nil {
			temp.Close()
			return err
		}
	}
	if err := temp.Sync(); err != nil {
		temp.Close()
		return err
	}
	if err := temp.Close(); err != nil {
		return err
	}
	return os.Rename(temp.Name(), channelFile(s.dir, channel))
}
