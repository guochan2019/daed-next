package prober

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"daed-next/internal/model"
)

const batchConcurrency = 12

const workerName = "daestudio-probe"

type entryRequest struct {
	Node    model.Node `json:",omitzero"`
	Nodes   []model.Node
	Timeout time.Duration
	Mark    int
}

func RunEntryWorker(in io.Reader, out io.Writer, batch bool) error {
	name, err := os.ReadFile("/proc/self/comm")
	if err != nil || strings.TrimSpace(string(name)) != workerName {
		return errors.New("入口测速子进程名称不匹配")
	}
	return processEntryRequest(in, out, batch)
}

func processEntryRequest(in io.Reader, out io.Writer, batch bool) error {
	var req entryRequest
	if err := json.NewDecoder(io.LimitReader(in, 20<<20)).Decode(&req); err != nil {
		return err
	}
	if req.Timeout <= 0 || req.Timeout > 5*time.Second {
		return errors.New("无效测速超时")
	}
	if batch {
		return json.NewEncoder(out).Encode(req.probe(context.Background()))
	}
	return json.NewEncoder(out).Encode(probeEntry(context.Background(), req.Node, req.Timeout, req.Mark))
}

func (req entryRequest) probe(ctx context.Context) []Result {
	results := make([]Result, len(req.Nodes))
	parallel(ctx, len(req.Nodes), batchConcurrency, func(i int) {
		results[i] = probeEntry(ctx, req.Nodes[i], req.Timeout, req.Mark)
	})
	return results
}

func runEntryBatch(ctx context.Context, nodes []model.Node, timeout time.Duration, mark int) []Result {
	req := entryRequest{Nodes: nodes, Timeout: timeout, Mark: mark}
	if mark >= 0 && runtime.GOOS != "linux" {
		return req.probe(ctx)
	}
	results, err := req.runChild(ctx)
	if err == nil {
		return results
	}
	results = make([]Result, len(nodes))
	now := time.Now().Format(time.RFC3339)
	for i, n := range nodes {
		results[i] = Result{ID: n.ID, Status: "error", CheckedAt: now, Error: err.Error()}
	}
	return results
}

func (req entryRequest) runChild(ctx context.Context) ([]Result, error) {
	if req.Mark < 0 {
		return nil, errors.New("请先保存并应用配置，启用入口测速直连规则")
	}
	// One exec gives all worker threads the process name matched by dae.
	dir, err := os.MkdirTemp("", "daestudio-probe-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, workerName)
	if err = os.Symlink("/proc/self/exe", path); err != nil {
		return nil, err
	}
	waves := (len(req.Nodes) + batchConcurrency - 1) / batchConcurrency
	child, cancel := context.WithTimeout(ctx, time.Duration(waves)*req.Timeout+2*time.Second)
	defer cancel()
	return req.execute(exec.CommandContext(child, path, "-entry-probe-batch"))
}

func (req entryRequest) execute(cmd *exec.Cmd) ([]Result, error) {
	data, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	cmd.Stdin = bytes.NewReader(data)
	data, err = cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("批量测速子进程失败：%w", err)
	}
	var results []Result
	if err = json.Unmarshal(data, &results); err != nil || len(results) != len(req.Nodes) {
		return nil, errors.New("批量测速子进程返回结果不完整")
	}
	for i, r := range results {
		if r.ID != req.Nodes[i].ID || r.Status == "" {
			return nil, errors.New("批量测速结果与节点不匹配")
		}
	}
	return results, nil
}
