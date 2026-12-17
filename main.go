package main

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	_ "embed"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

const userAgent = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"

//go:embed endpoints.json
var embeddedConfig []byte

type endpoint struct {
	Name     string  `json:"name"`
	Host     string  `json:"host"`
	LastMbps float64 `json:"last_mbps"`
	Enabled  bool    `json:"enabled"`
	URL      string  `json:"url"`
}

type excluded struct {
	Name      string `json:"name"`
	Direction string `json:"direction"`
	Reason    string `json:"reason"`
}

type fileConfig struct {
	Summary         string     `json:"summary"`
	DownloadSeconds int        `json:"download_seconds"`
	UploadSeconds   int        `json:"upload_seconds"`
	Download        []endpoint `json:"download"`
	Upload          []endpoint `json:"upload"`
	Excluded        []excluded `json:"excluded"`
}

type stream struct {
	name    string
	bytes   atomic.Int64
	mu      sync.Mutex
	status  int
	errText string
}

func (s *stream) add(n int) {
	if n > 0 {
		s.bytes.Add(int64(n))
	}
}

func (s *stream) setResult(code int, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if code != 0 {
		s.status = code
	}
	if err == nil || errors.Is(err, context.Canceled) || errors.Is(err, io.EOF) {
		return
	}
	if s.errText == "" {
		s.errText = err.Error()
	}
}

func (s *stream) snapshot() (status int, errText string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.status, s.errText
}

type directionReport struct {
	Seconds  int          `json:"seconds"`
	Warmup   int          `json:"warmup_seconds"`
	Elapsed  float64      `json:"elapsed_seconds"`
	NICMbps  float64      `json:"nic_mbps"`
	AppMbps  float64      `json:"app_mbps"`
	NICBytes uint64       `json:"nic_bytes"`
	AppBytes int64        `json:"app_bytes"`
	Streams  []streamLine `json:"streams"`
}

type streamLine struct {
	Name   string  `json:"name"`
	Mbps   float64 `json:"mbps"`
	Bytes  int64   `json:"bytes"`
	Status int     `json:"status"`
	Error  string  `json:"error,omitempty"`
}

var logf = func(format string, args ...any) {
	fmt.Printf(format, args...)
}

func main() {
	secondsFlag := flag.Int("seconds", 0, "measure window for both directions, in seconds")
	warmupFlag := flag.Int("warmup", 2, "warmup seconds excluded from the result")
	dumpFlag := flag.Bool("dump", false, "print adapter counters and exit")
	listFlag := flag.Bool("list", false, "print endpoints and exit")
	cliFlag := flag.Bool("cli", false, "print results in the console")
	flag.Parse()

	if *dumpFlag || *listFlag || *cliFlag {
		attachConsole()
		enableUTF8Console()
		if *dumpFlag {
			if err := dumpAdapters(); err != nil {
				fmt.Fprintln(os.Stderr, err)
				os.Exit(1)
			}
			return
		}
		os.Exit(runCLI(*secondsFlag, *warmupFlag, *listFlag))
	}
	runGUI()
}

func runCLI(secondsFlag, warmupFlag int, listOnly bool) int {

	cfg, err := loadConfig()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	downloads := enabled(cfg.Download)
	uploads := enabled(cfg.Upload)
	if listOnly {
		printCatalog(cfg, downloads, uploads)
		return 0
	}
	if len(downloads) == 0 && len(uploads) == 0 {
		fmt.Fprintln(os.Stderr, "内置配置里没有启用的接口")
		return 1
	}

	rows, err := readNICTable()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	nic, err := findActiveNIC(rows)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	ip := ipv4ForNIC(nic)
	nicIndex = nic.Index

	downSeconds := cfg.DownloadSeconds
	upSeconds := cfg.UploadSeconds
	if downSeconds <= 0 {
		downSeconds = 10
	}
	if upSeconds <= 0 {
		upSeconds = 10
	}
	if secondsFlag > 0 {
		downSeconds = secondsFlag
		upSeconds = secondsFlag
	}
	warmup := warmupFlag
	if warmup < 0 {
		warmup = 0
	}

	fmt.Printf("上下行测速  %s %s\n", runtime.Version(), runtime.GOARCH)
	fmt.Printf("网卡 %s  %s  %s\n", nic.Description, formatLink(nic.LinkBits), ipText(ip))
	fmt.Printf("测速地址已内置。计速用该网卡 64 位收发字节，强制 HTTP/1.1。预热 %d 秒不计入结果。\n", warmup)
	printCatalog(cfg, downloads, uploads)
	fmt.Println()

	payload := make([]byte, 128*1024)
	if _, err := rand.Read(payload); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}

	down := measure("下行", downloads, false, ip, downSeconds, warmup, nil)
	logf("\n")
	up := measure("上行", uploads, true, ip, upSeconds, warmup, payload)
	if path := saveReport(nic, ip, down, up); path != "" {
		logf("\n结果已写入 %s\n", path)
	}
	return 0
}

func saveReport(nic nicSnapshot, ip net.IP, down, up directionReport) string {
	report := map[string]any{
		"time": time.Now().Format("2006-01-02 15:04:05"),
		"go":   runtime.Version() + " " + runtime.GOARCH,
		"nic": map[string]any{
			"description": nic.Description,
			"alias":       nic.Alias,
			"link":        formatLink(nic.LinkBits),
			"ip":          ipText(ip),
		},
		"download": down,
		"upload":   up,
	}
	outPath := filepath.Join(exeDir(), "last_result_go.json")
	raw, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		logf("保存结果失败：%v\n", err)
		return ""
	}
	if err := os.WriteFile(outPath, raw, 0o644); err != nil {
		logf("保存结果失败：%v\n", err)
		return ""
	}
	return outPath
}

func measure(label string, items []endpoint, upload bool, ip net.IP, seconds, warmup int, payload []byte) directionReport {
	logf("\n%s %d 路，预热 %d 秒，计量 %d 秒\n", label, len(items), warmup, seconds)
	report := directionReport{Seconds: seconds, Warmup: warmup}
	if len(items) == 0 {
		logf("  没有启用的接口\n")
		return report
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	bodyCtx, stopBody := context.WithCancel(context.Background())
	defer stopBody()
	client := newClient(ip, upload)
	streams := make([]*stream, len(items))
	var wg sync.WaitGroup
	for i, item := range items {
		streams[i] = &stream{name: item.Name}
		wg.Add(1)
		go func(ep endpoint, st *stream) {
			defer wg.Done()
			if upload {
				runUpload(ctx, bodyCtx, client, ep, st, payload)
			} else {
				runDownload(ctx, client, ep, st)
			}
		}(item, streams[i])
	}

	if warmup > 0 {
		time.Sleep(time.Duration(warmup) * time.Second)
	}
	app0 := snapBytes(streams)
	in0, out0, err0 := counterByIndex(mustIndex())
	t0 := time.Now()
	time.Sleep(time.Duration(seconds) * time.Second)
	in1, out1, err1 := counterByIndex(mustIndex())
	app1 := snapBytes(streams)
	elapsed := time.Since(t0).Seconds()
	if upload {
		stopBody()
		waitDone(&wg, 5*time.Second)
		cancel()
	} else {
		cancel()
		waitDone(&wg, 3*time.Second)
	}

	var nicBytes uint64
	nicErr := err0
	if nicErr == nil {
		nicErr = err1
	}
	if nicErr == nil {
		if upload {
			nicBytes = out1 - out0
		} else {
			nicBytes = in1 - in0
		}
	}
	var appBytes int64
	lines := make([]streamLine, 0, len(streams))
	for i, st := range streams {
		delta := app1[i] - app0[i]
		if delta < 0 {
			delta = 0
		}
		appBytes += delta
		status, errText := st.snapshot()
		lines = append(lines, streamLine{
			Name:   st.name,
			Mbps:   mbps(float64(delta), elapsed),
			Bytes:  delta,
			Status: status,
			Error:  errText,
		})
	}
	sortLines(lines)
	for _, line := range lines {
		extra := ""
		if line.Bytes == 0 && line.Error != "" {
			extra = "  " + trimErr(line.Error)
		}
		httpStatus := "-"
		if line.Status != 0 {
			httpStatus = fmt.Sprintf("%d", line.Status)
		}
		logf("  %s  %s  %7.1f Mbps  HTTP %s%s\n", label, padName(line.Name, 12), line.Mbps, httpStatus, extra)
	}

	report.Elapsed = round2(elapsed)
	report.NICBytes = nicBytes
	report.AppBytes = appBytes
	report.NICMbps = mbps(float64(nicBytes), elapsed)
	report.AppMbps = mbps(float64(appBytes), elapsed)
	report.Streams = lines
	if nicErr != nil {
		logf("  %s  网卡计数读取失败：%v\n", label, nicErr)
		return report
	}
	logf("  %s  网卡 %s\n", label, formatSpeed(report.NICMbps))
	logf("  %s  程序 %s\n", label, formatSpeed(report.AppMbps))
	return report
}

var nicIndex uint32

func mustIndex() uint32 {
	return nicIndex
}

func runDownload(ctx context.Context, client *http.Client, ep endpoint, st *stream) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, ep.URL, nil)
	if err != nil {
		st.setResult(0, err)
		return
	}
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Accept", "*/*")
	req.Header.Set("Accept-Encoding", "identity")
	req.Header.Set("Connection", "close")
	resp, err := client.Do(req)
	if err != nil {
		st.setResult(0, err)
		return
	}
	defer resp.Body.Close()
	st.setResult(resp.StatusCode, nil)
	buf := make([]byte, 256*1024)
	for {
		n, readErr := resp.Body.Read(buf)
		st.add(n)
		if readErr != nil {
			st.setResult(resp.StatusCode, readErr)
			return
		}
	}
}

func runUpload(ctx, bodyCtx context.Context, client *http.Client, ep endpoint, st *stream, payload []byte) {
	body := &repeatReader{ctx: bodyCtx, payload: payload, counter: &st.bytes}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, ep.URL, body)
	if err != nil {
		st.setResult(0, err)
		return
	}
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("Connection", "close")
	req.ContentLength = -1
	resp, err := client.Do(req)
	if err != nil {
		st.setResult(0, err)
		return
	}
	defer resp.Body.Close()
	st.setResult(resp.StatusCode, nil)
	_, _ = io.Copy(io.Discard, resp.Body)
}

type repeatReader struct {
	ctx     context.Context
	payload []byte
	pos     int
	counter *atomic.Int64
}

func (r *repeatReader) Read(p []byte) (int, error) {
	if r.ctx.Err() != nil {
		return 0, io.EOF
	}
	if len(r.payload) == 0 {
		return 0, io.EOF
	}
	if r.pos >= len(r.payload) {
		r.pos = 0
	}
	n := copy(p, r.payload[r.pos:])
	r.pos += n
	r.counter.Add(int64(n))
	return n, nil
}

func newClient(ip net.IP, upload bool) *http.Client {
	dialer := &net.Dialer{Timeout: 8 * time.Second, KeepAlive: -1}
	if ip != nil {
		dialer.LocalAddr = &net.TCPAddr{IP: ip}
	}
	transport := &http.Transport{
		Proxy: func(*http.Request) (*url.URL, error) { return nil, nil },
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			conn, err := dialer.DialContext(ctx, "tcp4", addr)
			if err != nil {
				return nil, err
			}
			if tcp, ok := conn.(*net.TCPConn); ok {
				_ = tcp.SetNoDelay(true)
				_ = tcp.SetReadBuffer(1 << 20)
				// Large enough for a high-RTT path. The NIC counter is the
				// result, so bytes still sitting in this buffer are not counted.
				_ = tcp.SetWriteBuffer(512 << 10)
			}
			return conn, nil
		},
		ForceAttemptHTTP2:     false,
		TLSNextProto:          map[string]func(string, *tls.Conn) http.RoundTripper{},
		DisableCompression:    true,
		DisableKeepAlives:     true,
		TLSHandshakeTimeout:   8 * time.Second,
		ResponseHeaderTimeout: 12 * time.Second,
		ExpectContinueTimeout: 0,
		MaxIdleConnsPerHost:   -1,
	}
	client := &http.Client{Transport: transport}
	if upload {
		client.CheckRedirect = func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		}
	}
	return client
}

func snapBytes(streams []*stream) []int64 {
	out := make([]int64, len(streams))
	for i, st := range streams {
		out[i] = st.bytes.Load()
	}
	return out
}

func waitDone(wg *sync.WaitGroup, limit time.Duration) {
	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(limit):
	}
}

func sortLines(lines []streamLine) {
	for i := 1; i < len(lines); i++ {
		j := i
		for j > 0 && lines[j].Mbps > lines[j-1].Mbps {
			lines[j], lines[j-1] = lines[j-1], lines[j]
			j--
		}
	}
}

func mbps(bytes, seconds float64) float64 {
	if bytes <= 0 || seconds <= 0 {
		return 0
	}
	return bytes * 8 / seconds / 1_000_000
}

func formatSpeed(v float64) string {
	return fmt.Sprintf("%.1f Mbps（%.1f MB/s）", v, v/8)
}

func formatLink(bits uint64) string {
	switch {
	case bits >= 1_000_000_000 && bits%1_000_000_000 == 0:
		return fmt.Sprintf("%d Gbps", bits/1_000_000_000)
	case bits >= 1_000_000:
		return fmt.Sprintf("%.0f Mbps", float64(bits)/1e6)
	default:
		return fmt.Sprintf("%d bps", bits)
	}
}

func round2(v float64) float64 {
	return float64(int(v*100+0.5)) / 100
}

func trimErr(s string) string {
	s = strings.ReplaceAll(s, "\n", " ")
	if len(s) > 140 {
		return s[:140]
	}
	return s
}

func padName(s string, width int) string {
	w := 0
	for _, r := range s {
		if r > 127 {
			w += 2
		} else {
			w++
		}
	}
	if w >= width {
		return s
	}
	return s + strings.Repeat(" ", width-w)
}

func enabled(items []endpoint) []endpoint {
	out := make([]endpoint, 0, len(items))
	for _, item := range items {
		if item.Enabled && item.URL != "" {
			out = append(out, item)
		}
	}
	return out
}

func catalogLines(cfg fileConfig, downloads, uploads []endpoint) []string {
	lines := make([]string, 0, len(downloads)+len(uploads)+8)
	if cfg.Summary != "" {
		lines = append(lines, cfg.Summary)
	}
	lines = append(lines, usedEndpointLines(downloads, uploads)...)
	if len(cfg.Excluded) > 0 {
		lines = append(lines, "未纳入一键测试：")
		for _, item := range cfg.Excluded {
			lines = append(lines, "  "+item.Name+"："+item.Reason)
		}
	}
	return lines
}

func usedEndpointLines(downloads, uploads []endpoint) []string {
	lines := make([]string, 0, len(downloads)+len(uploads)+2)
	lines = append(lines, fmt.Sprintf("下行 %d 条", len(downloads)))
	for _, item := range downloads {
		lines = append(lines, fmt.Sprintf("  %s  %s", padName(item.Name, 14), item.Host))
	}
	lines = append(lines, fmt.Sprintf("上行 %d 条", len(uploads)))
	for _, item := range uploads {
		lines = append(lines, fmt.Sprintf("  %s  %s", padName(item.Name, 14), item.Host))
	}
	return lines
}

func printCatalog(cfg fileConfig, downloads, uploads []endpoint) {
	for _, line := range catalogLines(cfg, downloads, uploads) {
		fmt.Println(line)
	}
}

func loadConfig() (fileConfig, error) {
	var cfg fileConfig
	if err := json.Unmarshal(embeddedConfig, &cfg); err != nil {
		return fileConfig{}, fmt.Errorf("内置测速配置无法读取：%v", err)
	}
	return cfg, nil
}

func exeDir() string {
	exe, err := os.Executable()
	if err != nil {
		return "."
	}
	return filepath.Dir(exe)
}

func ipv4ForNIC(nic nicSnapshot) net.IP {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	var mac net.HardwareAddr
	if nic.MACLen == 6 {
		mac = append(net.HardwareAddr(nil), nic.MAC[:6]...)
	}
	for _, ifi := range ifaces {
		match := mac != nil && ifi.HardwareAddr.String() == mac.String()
		if !match && ifi.Name == nic.Alias {
			match = true
		}
		if !match {
			continue
		}
		addrs, err := ifi.Addrs()
		if err != nil {
			continue
		}
		for _, addr := range addrs {
			ipnet, ok := addr.(*net.IPNet)
			if !ok || ipnet.IP.To4() == nil || ipnet.IP.IsLoopback() {
				continue
			}
			return ipnet.IP.To4()
		}
	}
	return nil
}

func ipText(ip net.IP) string {
	if ip == nil {
		return "无 IPv4"
	}
	return ip.String()
}

func dumpAdapters() error {
	rows, err := readNICTable()
	if err != nil {
		return err
	}
	fmt.Printf("row=%d arch=%s\n", mibIfRow2Size, runtime.GOARCH)
	for _, row := range rows {
		fmt.Printf("idx=%d up=%v flags=0x%02x link=%s in=%d out=%d mac=%02x-%02x-%02x-%02x-%02x-%02x\n  alias=%s\n  desc=%s\n",
			row.Index, row.OperUp, row.Flags, formatLink(row.LinkBits), row.InOctets, row.OutOctets,
			row.MAC[0], row.MAC[1], row.MAC[2], row.MAC[3], row.MAC[4], row.MAC[5],
			row.Alias, row.Description)
	}
	if nic, err := findActiveNIC(rows); err == nil {
		fmt.Printf("selected idx=%d alias=%s\n", nic.Index, nic.Alias)
	}
	return nil
}

func enableUTF8Console() {
	kernel32 := syscall.NewLazyDLL("kernel32.dll")
	kernel32.NewProc("SetConsoleOutputCP").Call(65001)
	kernel32.NewProc("SetConsoleCP").Call(65001)
}
