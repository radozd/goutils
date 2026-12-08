package caches

import (
	"archive/tar"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/radozd/goutils/files"
)

type TarCache struct {
	Name         string
	file         *os.File
	lock         sync.Mutex
	appendOffset int64
}

func NewTarCache(fname string) *TarCache {
	return &TarCache{
		Name: fname,
	}
}

func (c *TarCache) Open() error {
	if !files.Exists(c.Name) {
		f, err := os.Create(c.Name)
		if err != nil {
			return err
		}
		f.Close()
	}

	f, err := os.OpenFile(c.Name, os.O_RDWR, os.ModePerm)
	if err != nil {
		return err
	}
	c.file = f
	c.appendOffset = -1
	return nil
}

func (c *TarCache) Close() error {
	return c.file.Close()
}

func (c *TarCache) seekToAppend() error {
	if c.appendOffset < 0 {
		if _, err := c.file.Seek(0, io.SeekStart); err != nil {
			return err
		}

		tr := tar.NewReader(c.file)
		var offset int64
		for {
			hdr, err := tr.Next()
			if err == io.EOF {
				break
			}
			if err != nil {
				return err
			}
			pos, err := c.file.Seek(0, io.SeekCurrent)
			if err != nil {
				return err
			}
			// TarCache writes regular files, padded to 512-byte blocks.
			offset = (pos + hdr.Size + 511) &^ 511
		}
		c.appendOffset = offset
	}
	_, err := c.file.Seek(c.appendOffset, io.SeekStart)
	return err
}

func (c *TarCache) finishAppend(tw *tar.Writer) error {
	if err := tw.Close(); err != nil {
		return err
	}
	pos, err := c.file.Seek(0, io.SeekCurrent)
	if err != nil {
		return err
	}
	if err := c.file.Truncate(pos); err != nil {
		return err
	}
	c.appendOffset = pos - 1024
	return nil
}

func (c *TarCache) PutFile(path string) error {
	c.lock.Lock()
	defer c.lock.Unlock()

	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()

	var stat os.FileInfo
	if stat, err = file.Stat(); err != nil {
		return err
	}
	if !stat.Mode().IsRegular() {
		return &os.PathError{Op: "PutFile", Path: path, Err: os.ErrInvalid}
	}

	if err = c.seekToAppend(); err != nil {
		return err
	}

	tw := tar.NewWriter(c.file)

	header := &tar.Header{
		Name:    filepath.Base(path),
		Size:    stat.Size(),
		Mode:    int64(stat.Mode()),
		ModTime: stat.ModTime(),
	}

	if err := tw.WriteHeader(header); err != nil {
		return err
	}
	if _, err := io.Copy(tw, file); err != nil {
		return err
	}
	return c.finishAppend(tw)
}

func (c *TarCache) PutBytes(path string, data []byte) error {
	c.lock.Lock()
	defer c.lock.Unlock()

	if err := c.seekToAppend(); err != nil {
		return err
	}

	tw := tar.NewWriter(c.file)

	header := &tar.Header{
		Name:    path,
		Size:    int64(len(data)),
		Mode:    0600,
		ModTime: time.Now(),
	}

	if err := tw.WriteHeader(header); err != nil {
		return err
	}
	if _, err := tw.Write(data); err != nil {
		return err
	}
	return c.finishAppend(tw)
}

func (c *TarCache) GetBytes(path string, first bool) ([]byte, error) {
	c.lock.Lock()
	defer c.lock.Unlock()

	if _, err := c.file.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}

	var buf []byte = nil
	tr := tar.NewReader(c.file)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}

		if hdr.Name == path {
			buf, err = io.ReadAll(tr)
			if err != nil {
				return nil, err
			}
			if first {
				break
			}
		}
	}
	return buf, nil
}

func (c *TarCache) ListFiles() ([]string, error) {
	c.lock.Lock()
	defer c.lock.Unlock()

	if _, err := c.file.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}

	dic := make(map[string]bool)
	tr := tar.NewReader(c.file)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}

		dic[hdr.Name] = true
	}

	list := make([]string, 0)
	for f := range dic {
		list = append(list, f)
	}
	return list, nil
}

func (c *TarCache) MemCache() (map[string][]byte, error) {
	c.lock.Lock()
	defer c.lock.Unlock()

	if _, err := c.file.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}

	cache := make(map[string][]byte)
	tr := tar.NewReader(c.file)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err == nil {
			cache[hdr.Name], err = io.ReadAll(tr)
		}
		if err != nil {
			return nil, err
		}
	}

	return cache, nil
}
