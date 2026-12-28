package storage

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

type ISOInfo struct {
	Name string `json:"name"`
	Size int64  `json:"size"`
}

type MassStorage struct {
	gadgetLun     string
	isoDir        string
	maxUploadSize int64
}

func NewMassStorage(gadgetLun, isoDir string, maxUploadSize int64) (*MassStorage, error) {
	if err := os.MkdirAll(isoDir, 0755); err != nil {
		return nil, fmt.Errorf("create iso dir: %w", err)
	}
	return &MassStorage{
		gadgetLun:     gadgetLun,
		isoDir:        isoDir,
		maxUploadSize: maxUploadSize,
	}, nil
}

// ListISOs 列出ISO目录下的文件
func (ms *MassStorage) ListISOs() ([]ISOInfo, error) {
	entries, err := os.ReadDir(ms.isoDir)
	if err != nil {
		return nil, err
	}

	var result []ISOInfo
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		lower := strings.ToLower(name)
		if !strings.HasSuffix(lower, ".iso") && !strings.HasSuffix(lower, ".img") {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		result = append(result, ISOInfo{Name: name, Size: info.Size()})
	}
	return result, nil
}

// Mount 挂载ISO文件到USB Mass Storage gadget
func (ms *MassStorage) Mount(filename string) error {
	// 防止路径穿越
	if strings.Contains(filename, "/") || strings.Contains(filename, "\\") || strings.Contains(filename, "..") {
		return fmt.Errorf("invalid filename")
	}

	fullPath := filepath.Join(ms.isoDir, filename)
	if _, err := os.Stat(fullPath); err != nil {
		return fmt.Errorf("iso file not found: %s", filename)
	}

	return os.WriteFile(ms.gadgetLun, []byte(fullPath), 0644)
}

// Unmount 卸载当前挂载的ISO
func (ms *MassStorage) Unmount() error {
	return os.WriteFile(ms.gadgetLun, []byte(""), 0644)
}

// GetMounted 获取当前挂载的ISO路径
func (ms *MassStorage) GetMounted() (string, error) {
	data, err := os.ReadFile(ms.gadgetLun)
	if err != nil {
		return "", err
	}
	mounted := strings.TrimSpace(string(data))
	if mounted == "" {
		return "", nil
	}
	return filepath.Base(mounted), nil
}

// Upload 上传ISO文件
func (ms *MassStorage) Upload(r io.Reader, filename string, size int64) error {
	if strings.Contains(filename, "/") || strings.Contains(filename, "\\") || strings.Contains(filename, "..") {
		return fmt.Errorf("invalid filename")
	}
	if size > ms.maxUploadSize {
		return fmt.Errorf("file too large (max %d bytes)", ms.maxUploadSize)
	}

	dst := filepath.Join(ms.isoDir, filename)
	f, err := os.Create(dst)
	if err != nil {
		return err
	}
	defer f.Close()

	_, err = io.Copy(f, io.LimitReader(r, ms.maxUploadSize))
	return err
}

// Delete 删除ISO文件
func (ms *MassStorage) Delete(filename string) error {
	if strings.Contains(filename, "/") || strings.Contains(filename, "\\") || strings.Contains(filename, "..") {
		return fmt.Errorf("invalid filename")
	}

	// 如果正在挂载，先卸载
	mounted, _ := ms.GetMounted()
	if mounted == filename {
		ms.Unmount()
	}

	return os.Remove(filepath.Join(ms.isoDir, filename))
}
