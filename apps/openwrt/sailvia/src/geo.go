package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

func (s *service) dataDir(snapshot *Snapshot) string {
	if snapshot.Settings.SystemGeo {
		return filepath.Join(s.dir, "geo")
	}
	return filepath.Dir(s.statePath)
}

// Never let the core write its cache or replace files in another package's
// data directory. Use bounded private copies on tmpfs, not the flash overlay.
func copyGeoFiles(source, dest string, rules []Rule) error {
	if err := os.MkdirAll(dest, 0700); err != nil {
		return errors.New("无法准备临时 Geo 数据目录")
	}
	done := map[string]bool{}
	for i, r := range rules {
		if !r.Enabled {
			continue
		}
		name := map[string]string{"GEOIP": "geoip.dat", "GEOSITE": "geosite.dat"}[r.Kind]
		if name == "" || done[name] {
			continue
		}
		if err := copyGeoFile(filepath.Join(source, name), filepath.Join(dest, name)); err != nil {
			return fmt.Errorf("第 %d 条规则无法读取系统 %s，请安装或检查 Geo 数据及临时空间", i+1, name)
		}
		done[name] = true
	}
	return nil
}

func copyGeoFile(src, dst string) error {
	const maxSize = 48 << 20
	f, err := os.Open(src)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() < 1 || info.Size() > maxSize {
		return errors.New("无效 Geo 文件")
	}
	out, err := os.CreateTemp(filepath.Dir(dst), ".geo-*")
	if err != nil {
		return err
	}
	defer os.Remove(out.Name())
	n, err := io.Copy(out, io.LimitReader(f, maxSize+1))
	closeErr := out.Close()
	if err != nil || closeErr != nil || n != info.Size() {
		return errors.New("Geo 文件复制失败")
	}
	return os.Rename(out.Name(), dst)
}
