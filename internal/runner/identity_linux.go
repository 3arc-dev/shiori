//go:build linux

package runner

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

func identify(pid int) (Identity, error) {
	if pid <= 0 {
		return Identity{}, fmt.Errorf("invalid pid %d", pid)
	}
	statPath := filepath.Join("/proc", strconv.Itoa(pid), "stat")
	data, err := os.ReadFile(statPath)
	if err != nil {
		return Identity{}, notFound(err)
	}
	line := string(data)
	close := strings.LastIndexByte(line, ')')
	if close < 0 || close+2 >= len(line) {
		return Identity{}, fmt.Errorf("invalid proc stat for pid %d", pid)
	}
	fields := strings.Fields(line[close+2:]) // field 3 starts after comm
	// In the complete stat record, fields[0] is state, fields[1] ppid,
	// fields[2] pgrp, and fields[19] starttime (field 22 overall).
	if len(fields) <= 19 {
		return Identity{}, fmt.Errorf("short proc stat for pid %d", pid)
	}
	pgid, err := strconv.Atoi(fields[2])
	if err != nil {
		return Identity{}, fmt.Errorf("invalid process group for pid %d: %w", pid, err)
	}
	if _, err := strconv.ParseUint(fields[19], 10, 64); err != nil {
		return Identity{}, fmt.Errorf("invalid process start tick: %w", err)
	}
	bootID, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil {
		return Identity{}, err
	}
	boot := strings.TrimSpace(string(bootID))
	if boot == "" {
		return Identity{}, errors.New("boot ID is unavailable")
	}
	started := boot + ":" + fields[19]

	uid, err := procUID(pid)
	if err != nil {
		return Identity{}, err
	}
	// Ensure the stat record still identifies the process whose UID was read.
	current, err := os.ReadFile(statPath)
	if err != nil {
		return Identity{}, notFound(err)
	}
	index := strings.LastIndexByte(string(current), ')')
	if index < 0 {
		return Identity{}, errors.New("invalid proc stat")
	}
	next := strings.Fields(string(current[index+1:]))
	if len(next) <= 19 || next[19] != fields[19] || next[2] != fields[2] {
		return Identity{}, errors.New("process identity changed during lookup")
	}
	return Identity{PID: pid, PGID: pgid, UID: uid, StartedAt: started}, nil
}

func procUID(pid int) (int, error) {
	file, err := os.Open(filepath.Join("/proc", strconv.Itoa(pid), "status"))
	if err != nil {
		return 0, notFound(err)
	}
	defer file.Close()
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		line := scanner.Text()
		if !strings.HasPrefix(line, "Uid:") {
			continue
		}
		parts := strings.Fields(line)
		if len(parts) < 3 {
			return 0, errors.New("invalid proc status uid")
		}
		uid, parseErr := strconv.Atoi(parts[2])
		if parseErr != nil {
			return 0, fmt.Errorf("invalid process uid: %w", parseErr)
		}
		return uid, nil
	}
	if err := scanner.Err(); err != nil {
		return 0, err
	}
	return 0, errors.New("process uid is unavailable")
}
