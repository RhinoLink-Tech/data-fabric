package main

import (
	"context"
	"errors"
	"io"
	"os"
	"strings"

	"github.com/RhinoLink-Tech/data-fabric/internal/permissiondemo"
)

func openPermissionDemo(ctx context.Context, path string) (*permissiondemo.Engine, error) {
	if path == "" {
		return nil, nil
	}
	// Never log a secret path, DSN, or an underlying driver error.
	invalid := errors.New("cannot initialize isolated WorkBuddy permission demo")
	file, err := os.Open(path)
	if err != nil {
		return nil, invalid
	}
	defer file.Close()
	const limit = 8192
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > limit {
		return nil, invalid
	}
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	dsn := strings.TrimSuffix(strings.TrimSuffix(string(data), "\n"), "\r")
	if err != nil || len(data) > limit || dsn == "" || strings.TrimSpace(dsn) != dsn || strings.ContainsAny(dsn, "\r\n\x00") {
		return nil, invalid
	}
	reader, err := permissiondemo.Open(ctx, dsn)
	if err != nil {
		return nil, invalid
	}
	return reader, nil
}
