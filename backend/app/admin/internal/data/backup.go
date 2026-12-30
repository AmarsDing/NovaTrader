package data

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"server/app/admin/internal/gateway"
	"server/pkg/privatefile"
)

// 备份用的两个环境变量：可执行文件与输出目录。
// 默认 pg_dump 走 PATH，输出到当前工作目录下的 backups/。
const (
	envBackupDir = "NT_BACKUP_DIR"
	envPgDump    = "NT_PG_DUMP"

	backupTimeout = 60 * time.Minute
	backupStderrN = 300
)

// Backup 用 pg_dump 导出一份逻辑备份，文件名带库名与时间戳。
// 备份目录与 pg_dump 路径可用 NT_BACKUP_DIR / NT_PG_DUMP 覆盖。
// 失败时删掉半成品文件，绝不留下看似成功的空备份。
func (s *AuditStore) Backup(ctx context.Context) (gateway.BackupResult, error) {
	if s == nil || s.pg == nil {
		return gateway.BackupResult{}, errors.New("postgres 未配置")
	}
	pg := s.pg
	host := strings.TrimSpace(pg.GetHost())
	user := strings.TrimSpace(pg.GetUser())
	db := strings.TrimSpace(pg.GetDatabase())
	pass := pg.GetPassword()
	if host == "" || user == "" || db == "" {
		if strings.TrimSpace(pg.GetDsn()) != "" {
			return gateway.BackupResult{}, errors.New("备份暂时只认 host/user/database 三项配置；当前用的是 dsn，请把连接信息拆成显式字段")
		}
		return gateway.BackupResult{}, errors.New("postgres 缺 host/user/database，无法备份")
	}
	port := pg.GetPort()
	if port == 0 {
		port = 5432
	}
	bin := envOr(envPgDump, "pg_dump")
	if _, err := exec.LookPath(bin); err != nil {
		return gateway.BackupResult{}, fmt.Errorf("找不到 pg_dump（%s）", bin)
	}
	dir := envOr(envBackupDir, "backups")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return gateway.BackupResult{}, fmt.Errorf("备份目录不可写：%w", err)
	}

	started := time.Now()
	restore := envOr("NT_PG_RESTORE", filepath.Join(filepath.Dir(bin), "pg_restore"))
	if _, err := exec.LookPath(restore); err != nil {
		return gateway.BackupResult{}, fmt.Errorf("找不到 pg_restore：%w", err)
	}
	created, err := os.CreateTemp(dir, "novatrader-"+filepath.Base(db)+"-"+started.Format("20060102-150405")+"-*.partial")
	if err != nil {
		return gateway.BackupResult{}, fmt.Errorf("备份文件建不了：%w", err)
	}
	file := created.Name()
	defer os.Remove(file)
	if err := privatefile.Restrict(file); err != nil {
		_ = created.Close()
		return gateway.BackupResult{}, err
	}
	if err := created.Close(); err != nil {
		return gateway.BackupResult{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, backupTimeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, bin,
		"-h", host,
		"-p", strconv.Itoa(int(port)),
		"-U", user,
		"-d", db,
		"-f", file,
		"--no-owner", "--no-privileges", "--format=custom", "--compress=1", "--lock-wait-timeout=10s", "--no-password",
	)
	// 口令只进子进程环境，不落命令行、不进日志。
	cmd.Env = append(os.Environ(), "PGPASSWORD="+pass)
	if ssl := strings.TrimSpace(pg.GetSslMode()); ssl != "" {
		cmd.Env = append(cmd.Env, "PGSSLMODE="+ssl)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return gateway.BackupResult{}, fmt.Errorf("pg_dump 中断：%w", ctx.Err())
		}
		_ = os.Remove(file)
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		if pass != "" {
			msg = strings.ReplaceAll(msg, pass, "***")
		}
		return gateway.BackupResult{}, fmt.Errorf("pg_dump 失败：%s", clip(msg, backupStderrN))
	}
	info, err := os.Stat(file)
	if err != nil {
		return gateway.BackupResult{}, fmt.Errorf("备份文件读不到：%w", err)
	}
	if info.Size() == 0 {
		return gateway.BackupResult{}, errors.New("备份为空")
	}
	toc, err := exec.CommandContext(ctx, restore, "--list", file).Output()
	if err != nil {
		return gateway.BackupResult{}, fmt.Errorf("备份目录读取失败：%w", err)
	}
	for _, table := range []string{"trade_cash", "positions", "trade_order", "trade_fill", "execution_intents"} {
		if !bytes.Contains(toc, []byte(" TABLE DATA public "+table+" ")) {
			return gateway.BackupResult{}, fmt.Errorf("备份缺少账本表 %s", table)
		}
	}
	if err := privatefile.Restrict(file); err != nil {
		return gateway.BackupResult{}, fmt.Errorf("备份文件权限设置失败：%w", err)
	}
	final := strings.TrimSuffix(file, ".partial") + ".dump"
	if err := os.Rename(file, final); err != nil {
		return gateway.BackupResult{}, err
	}
	return gateway.BackupResult{
		Path:       final,
		Size:       info.Size(),
		Database:   db,
		DurationMs: time.Since(started).Milliseconds(),
		At:         started,
	}, nil
}

func envOr(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}
