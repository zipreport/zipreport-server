// SPDX-License-Identifier: MIT

package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const containerLabel = "zipreport-bench"

func docker(ctx context.Context, args ...string) (string, error) {
	var out, errOut bytes.Buffer
	cmd := exec.CommandContext(ctx, "docker", args...)
	cmd.Stdout, cmd.Stderr = &out, &errOut
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("docker %s: %w: %s", args[0], err, strings.TrimSpace(errOut.String()))
	}
	return strings.TrimSpace(out.String()), nil
}

// imageID returns the local image's id and digests, pulling it if it is not there.
func imageID(ref string) (string, error) {
	ctx := context.Background()
	const format = "{{.Id}} {{range .RepoDigests}}{{.}} {{end}}"
	out, err := docker(ctx, "image", "inspect", "--format", format, ref)
	if err == nil {
		return out, nil
	}
	if _, err := docker(ctx, "pull", ref); err != nil {
		return "", fmt.Errorf("image %s is neither present nor pullable: %w", ref, err)
	}
	return docker(ctx, "image", "inspect", "--format", format, ref)
}

type server struct {
	name, url, key string
	started        time.Time
	unpinned       bool // Docker dropped --cpuset-cpus
}

// serverConfig is the image's sample configuration with the run's concurrency and the lane's settings.
func serverConfig(o *options, l lane) map[string]any {
	zipReport := map[string]any{
		"readTimeoutSeconds": 300, "writeTimeoutSeconds": 300,
		"concurrency": o.concurrency, "baseHttpPort": 22000,
	}
	for k, v := range l.ZipReport {
		zipReport[k] = v
	}
	return map[string]any{
		"apiServer": map[string]any{
			"host": "", "port": 6543, "readTimeout": 600, "writeTimeout": 720,
			"authTokenHeader": "X-Auth-Key", "defaultSecurityHeaders": true,
		},
		"zipReport": zipReport,
		"log":       map[string]any{"level": "error"},
	}
}

func startLane(o *options, l lane, out string) (*server, error) {
	for attempt := 1; ; attempt++ {
		s, err := runLane(o, l, out)
		// rootless Docker sometimes picks a host port that is in use
		if err == nil || attempt == 3 || !strings.Contains(err.Error(), "address already in use") {
			return s, err
		}
	}
}

func runLane(o *options, l lane, out string) (*server, error) {
	config := filepath.Join(out, "config-"+l.Name+".json")
	if err := writeJSON(config, serverConfig(o, l)); err != nil {
		return nil, err
	}
	config, err := filepath.Abs(config)
	if err != nil {
		return nil, err
	}
	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		return nil, err
	}
	s := &server{name: containerLabel + "-" + l.Name + "-" + hex.EncodeToString(secret[:4]), key: hex.EncodeToString(secret)}
	args := []string{"run", "-d", "--name", s.name, "--label", containerLabel,
		"-p", "127.0.0.1::6543",
		"--cpus", strconv.Itoa(o.cpus), "--cpuset-cpus", o.cpuset, "--memory", o.memory, "--shm-size", o.shmSize,
		"-e", "ZIPREPORT_API_KEY", "-v", config + ":/app/config/config.json:ro"}
	args = append(append(args, l.DockerArgs...), l.Image)
	cmd := exec.Command("docker", args...)
	cmd.Env = append(os.Environ(), "ZIPREPORT_API_KEY="+s.key) // not on the command line
	s.started = time.Now()
	if data, err := cmd.CombinedOutput(); err != nil {
		s.stop()
		return nil, fmt.Errorf("starting lane %s: %w: %s", l.Name, err, data)
	}
	port, err := docker(context.Background(), "port", s.name, "6543/tcp")
	if err != nil {
		s.stop()
		return nil, err
	}
	s.url = "http://" + strings.SplitN(port, "\n", 2)[0]
	set, err := docker(context.Background(), "inspect", "--format", "{{.HostConfig.CpusetCpus}}", s.name)
	if err != nil {
		s.stop()
		return nil, err
	}
	s.unpinned = o.cpuset != "" && set == ""
	return s, nil
}

func (s *server) stop() {
	_, _ = docker(context.Background(), "rm", "-f", "-v", s.name)
}

func (s *server) logs() string {
	cmd := exec.Command("docker", "logs", "--tail", "30", s.name)
	data, _ := cmd.CombinedOutput()
	return string(data)
}

func (s *server) cat(path string) (string, error) {
	return docker(context.Background(), "exec", s.name, "cat", path)
}

// cpuUsec is the CPU time the container has used.
func (s *server) cpuUsec() (int64, error) {
	stat, err := s.cat("/sys/fs/cgroup/cpu.stat")
	if err != nil {
		return 0, err
	}
	for _, line := range strings.Split(stat, "\n") {
		if v, ok := strings.CutPrefix(line, "usage_usec "); ok {
			return strconv.ParseInt(v, 10, 64)
		}
	}
	return 0, errors.New("cpu.stat has no usage_usec")
}

// request is one render of a case against a server.
type request struct {
	body        []byte
	contentType string
}

func newRequest(zpt []byte, fields map[string]string) (*request, error) {
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	part, err := w.CreateFormFile("report", "report.zpt")
	if err != nil {
		return nil, err
	}
	if _, err := part.Write(zpt); err != nil {
		return nil, err
	}
	for k, v := range fields {
		if err := w.WriteField(k, v); err != nil {
			return nil, err
		}
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	return &request{body: body.Bytes(), contentType: w.FormDataContentType()}, nil
}

// caseRequest builds the request for a case; settling_time 0, as the default wait would hide the engines.
func caseRequest(c benchCase, corpus string) (*request, error) {
	zpt, err := os.ReadFile(filepath.Join(corpus, c.Name+".zpt"))
	if err != nil {
		return nil, err
	}
	fields := map[string]string{"script": c.Script, "settling_time": "0", "timeout_job": "600", "timeout_js": "120"}
	for k, v := range c.Fields {
		fields[k] = v
	}
	return newRequest(zpt, fields)
}

var httpClient = &http.Client{
	Timeout:   10 * time.Minute,
	Transport: &http.Transport{MaxIdleConnsPerHost: 64},
}

func (s *server) render(r *request) (status int, pdf []byte, err error) {
	req, err := http.NewRequest(http.MethodPost, s.url+"/v2/render", bytes.NewReader(r.body))
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Content-Type", r.contentType)
	req.Header.Set("X-Auth-Key", s.key)
	resp, err := httpClient.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	pdf, err = io.ReadAll(resp.Body)
	if err == nil && (resp.StatusCode != http.StatusOK || !bytes.HasPrefix(pdf, []byte("%PDF-"))) {
		var message struct {
			Message any `json:"message"`
		}
		_ = json.Unmarshal(pdf, &message)
		err = fmt.Errorf("status %d, no PDF: %v", resp.StatusCode, message.Message)
	}
	return resp.StatusCode, pdf, err
}

// waitFirstPDF renders until the server answers with a PDF: the time from container start to first PDF.
func (s *server) waitFirstPDF(r *request) (time.Duration, error) {
	deadline := time.Now().Add(90 * time.Second)
	for {
		status, _, err := s.render(r)
		if err == nil {
			return time.Since(s.started), nil
		}
		if status != 0 || time.Now().After(deadline) {
			return 0, fmt.Errorf("server %s did not render: %w\n%s", s.name, err, s.logs())
		}
		time.Sleep(20 * time.Millisecond)
	}
}
