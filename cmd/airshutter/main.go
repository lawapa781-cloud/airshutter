package main

import (
	"bufio"
	"context"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"airshutter/pkg/canon"
	"airshutter/pkg/ptpip"
	"airshutter/pkg/webui"
)

const version = "v0.4.2"

func main() {
	if len(os.Args) < 2 {
		runUI(nil)
		return
	}

	subcmd := os.Args[1]
	switch subcmd {
	case "ui":
		runUI(os.Args[2:])
	case "scan":
		runScan()
	case "probe":
		runProbe(os.Args[2:])
	case "read":
		runRead(os.Args[2:])
	case "inspect":
		runInspect(os.Args[2:])
	case "version", "--version", "-v":
		fmt.Printf("AirShutter %s\n", version)
	case "help", "--help", "-h":
		printUsage()
	default:
		fmt.Fprintf(os.Stderr, "未知命令: %s\n\n", subcmd)
		printUsage()
		os.Exit(1)
	}
}

func runScan() {
	fmt.Println("正在扫描局域网内的 Wi-Fi 相机 (_ptp._tcp.local.) ...")
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	cams, err := (ptpip.MDNSDiscoverer{}).Discover(ctx)
	if err != nil {
		fmt.Fprintf(os.Stderr, "扫描失败: %v\n", err)
		os.Exit(1)
	}
	if len(cams) == 0 {
		fmt.Println("未发现支持 PTP/IP 的相机，请确认相机已连入同一路由器并保持配对界面。")
		return
	}
	for _, c := range cams {
		fmt.Printf("- %s  IP: %s  端口: %d\n", c.Name, c.IP, c.Port)
	}
}

func runUI(args []string) {
	fs := flag.NewFlagSet("ui", flag.ExitOnError)
	addr := fs.String("addr", "127.0.0.1:18080", "本地 Web UI 监听地址")
	_ = fs.Parse(args)
	if err := webui.Serve(*addr); err != nil {
		fmt.Fprintf(os.Stderr, "Web UI 启动失败: %v\n", err)
		os.Exit(1)
	}
}

func printUsage() {
	fmt.Println("AirShutter — 无需数据线，通过 Wi-Fi 查相机快门与诊断工具 (PTP/IP)")
	fmt.Println()
	fmt.Println("用法:")
	fmt.Println("  airshutter [ui] [--addr 127.0.0.1:18080]   启动本地极简网页界面（双击默认模式）")
	fmt.Println("  airshutter scan                            自动扫描局域网内的佳能 Wi-Fi 相机")
	fmt.Println("  airshutter probe --ip <相机IP> [--port 15740] [--dump-log report.txt] [--debug]")
	fmt.Println("  airshutter read    --ip <相机IP> [--verify-diff] [--dump-log report.txt] [--debug]")
	fmt.Println("  airshutter inspect [--ip <相机IP>] [--dump-log inspect.txt] [--debug]")
	fmt.Println("  airshutter version")
	fmt.Println()
	fmt.Println("说明:")
	fmt.Println("  probe         仅执行标准 PTP 握手与 GetDeviceInfo，100% 只读安全，不触发任何工厂指令。")
	fmt.Println("  read          只读查询快门次数（仅使用 MonOpen / MonReadAndGetData / MonClose）。")
	fmt.Println("  --verify-diff 差值核验模式：先读一次基准值，提示拍 5 张后再读一次，核对增量。")
}

func connectAndFetchInfo(ip string, port int, timeout time.Duration, debug bool) (*ptpip.Client, *ptpip.DeviceInfo, error) {
	var hexLogger func(string, ptpip.Packet)
	if debug {
		hexLogger = func(dir string, pkt ptpip.Packet) {
			fmt.Fprintln(os.Stderr, ptpip.FormatHexPacket(dir, pkt))
		}
	}

	client := ptpip.NewClient(ptpip.Config{
		IP:           ip,
		Port:         port,
		FriendlyName: "AirShutter",
		Timeout:      timeout,
		HexLogger:    hexLogger,
	})

	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	if err := client.Connect(ctx); err != nil {
		return nil, nil, err
	}
	if err := client.OpenSession(1); err != nil {
		_ = client.Close()
		return nil, nil, err
	}
	info, err := client.GetDeviceInfo()
	if err != nil {
		_ = client.CloseSession()
		_ = client.Close()
		return nil, nil, err
	}
	return client, info, nil
}

func runProbe(args []string) {
	fs := flag.NewFlagSet("probe", flag.ExitOnError)
	ip := fs.String("ip", "", "相机在局域网中的 IP 地址 (必填)")
	port := fs.Int("port", ptpip.DefaultPort, "PTP/IP 端口 (默认 15740)")
	timeout := fs.Duration("timeout", 15*time.Second, "连接与通信超时时间")
	dumpLog := fs.String("dump-log", "", "将脱敏诊断日志保存到指定文件")
	debug := fs.Bool("debug", false, "打印底层 PTP/IP 十六进制报文日志")
	_ = fs.Parse(args)

	if *ip == "" {
		fmt.Fprintln(os.Stderr, "错误: 请通过 --ip 指定相机的 IP 地址，例如: airshutter probe --ip 192.168.31.7")
		os.Exit(1)
	}

	fmt.Printf("正在连接相机 %s:%d ...\n", *ip, *port)
	client, info, err := connectAndFetchInfo(*ip, *port, *timeout, *debug)
	if err != nil {
		fmt.Fprintf(os.Stderr, "连接失败: %v\n", err)
		os.Exit(1)
	}
	defer func() {
		_ = client.CloseSession()
		_ = client.Close()
	}()

	report := canon.FormatDiagnosticReport(info, client.CameraHandshakeInfo())
	fmt.Println()
	fmt.Print(report)

	if info.SupportsOperation(canon.OpCanonFactorySend) && info.SupportsOperation(canon.OpCanonFactoryRecv) {
		fmt.Println("[结果] 该机型支持佳能工厂通道 (0x9052 / 0x9053)，可执行 airshutter inspect 或 airshutter read 读取快门数！")
	} else if info.SupportsOperation(canon.OpCanonGetEvent) || info.SupportsOperation(canon.OpGetDevicePropValue) {
		fmt.Println("[结果] 未检测到 0x9052 / 0x9053，但支持标准 EOS 属性读取，可执行 airshutter inspect 尝试 0xD1AC (6D/70D 等) 快门回退读取。")
	} else {
		fmt.Println("[结果] 未在支持列表中检测到 0x9052 / 0x9053。")
	}

	if *dumpLog != "" {
		if err := os.WriteFile(*dumpLog, []byte(report), 0644); err != nil {
			fmt.Fprintf(os.Stderr, "保存诊断日志失败: %v\n", err)
			os.Exit(1)
		}
		fmt.Printf("已将脱敏诊断日志保存至: %s\n", *dumpLog)
	}
}

func runRead(args []string) {
	fs := flag.NewFlagSet("read", flag.ExitOnError)
	ip := fs.String("ip", "", "相机在局域网中的 IP 地址 (必填)")
	port := fs.Int("port", ptpip.DefaultPort, "PTP/IP 端口 (默认 15740)")
	timeout := fs.Duration("timeout", 15*time.Second, "连接与通信超时时间")
	verifyDiff := fs.Bool("verify-diff", false, "差值核验模式：拍 5 张照片前后对比计数增量")
	dumpLog := fs.String("dump-log", "", "将脱敏诊断与读取结果保存到指定文件")
	debug := fs.Bool("debug", false, "打印底层 PTP/IP 十六进制报文日志")
	_ = fs.Parse(args)

	if *ip == "" {
		fmt.Fprintln(os.Stderr, "错误: 请通过 --ip 指定相机的 IP 地址，例如: airshutter read --ip 192.168.31.7")
		os.Exit(1)
	}

	readOnce := func(label string) (*ptpip.DeviceInfo, *canon.CounterSnapshot, string) {
		fmt.Printf("[%s] 正在连接相机 %s:%d ...\n", label, *ip, *port)
		client, info, err := connectAndFetchInfo(*ip, *port, *timeout, *debug)
		if err != nil {
			fmt.Fprintf(os.Stderr, "连接失败: %v\n", err)
			os.Exit(1)
		}
		defer func() {
			_ = client.CloseSession()
			_ = client.Close()
		}()

		// Standard Canon EOS Utility remote-mode init so the camera exits the pairing wait screen cleanly.
		if info.SupportsOperation(canon.OpCanonSetRemoteMode) {
			_, _, _ = client.SendOperation(canon.OpCanonSetRemoteMode, nil, 1)
		}
		if info.SupportsOperation(canon.OpCanonSetEventMode) {
			_, _, _ = client.SendOperation(canon.OpCanonSetEventMode, nil, 1)
		}

		var snap *canon.CounterSnapshot
		if info.SupportsOperation(canon.OpCanonFactorySend) && info.SupportsOperation(canon.OpCanonFactoryRecv) {
			var rerr error
			snap, rerr = canon.ReadCounters(client)
			if rerr != nil {
				fmt.Fprintf(os.Stderr, "读取快门失败: %v\n", rerr)
				os.Exit(1)
			}
		} else {
			// Fallback to InspectCamera so legacy DIGIC 5+ (e.g. 6D / 70D 0xD1AC) also works in `airshutter read`
			irep, ierr := canon.InspectCamera(client, info)
			if ierr != nil || !irep.HasShutter {
				fmt.Fprintf(os.Stderr, "错误: 设备 %s 不支持 0x9052/0x9053 且未返回 0xD1AC 快门属性。\n", info.Model)
				os.Exit(1)
			}
			snap = &canon.CounterSnapshot{
				ShutterCount: irep.ShutterCount,
				ShutterRaw:   irep.ShutterRaw,
				MirrorCount:  irep.MirrorCount,
				MirrorRaw:    irep.MirrorRaw,
				HasMirror:    irep.HasMirror,
			}
		}
		report := canon.FormatDiagnosticReport(info, client.CameraHandshakeInfo())
		return info, snap, report
	}

	info, snap1, report := readOnce("基准读取")
	printSnapshot("读取结果", info, snap1)

	var logBuilder strings.Builder
	logBuilder.WriteString(report)
	fmt.Fprintf(&logBuilder, "Baseline Shutter: %d (raw: %s)\n", snap1.ShutterCount, canon.FormatRawHex(snap1.ShutterRaw))
	if snap1.HasMirror {
		fmt.Fprintf(&logBuilder, "Baseline Mirror:  %d (raw: %s)\n", snap1.MirrorCount, canon.FormatRawHex(snap1.MirrorRaw))
	}

	if *verifyDiff {
		fmt.Println()
		fmt.Println("------------------------------------------------")
		fmt.Println("请拿起相机手动按快门拍 5 张照片（如快门被锁定可先切回拍摄状态或等待 2 秒），")
		fmt.Print("拍完后回到这里按【回车键 (Enter)】进行第二次读取核验...")
		_, _ = bufio.NewReader(os.Stdin).ReadString('\n')

		_, snap2, _ := readOnce("复核读取")
		printSnapshot("复核结果", info, snap2)

		deltaShutter := int64(snap2.ShutterCount) - int64(snap1.ShutterCount)
		fmt.Println()
		fmt.Printf("=== 差值核验汇总 ===\n")
		fmt.Printf("快门计数变化: %d -> %d (增量: %+d)\n", snap1.ShutterCount, snap2.ShutterCount, deltaShutter)
		if snap1.HasMirror && snap2.HasMirror {
			deltaMirror := int64(snap2.MirrorCount) - int64(snap1.MirrorCount)
			fmt.Printf("反光板计数变化: %d -> %d (增量: %+d)\n", snap1.MirrorCount, snap2.MirrorCount, deltaMirror)
		}
		if deltaShutter == 5 {
			fmt.Println("[核验通过] 快门增量精确等于 +5，计数器地址与解码规则 100% 准确！")
		} else {
			fmt.Println("[提示] 增量与 5 存在差异（请结合上方 Raw Hex 与实际拍摄张数核对）。")
		}

		fmt.Fprintf(&logBuilder, "Verify Shutter:   %d (raw: %s, delta: %+d)\n", snap2.ShutterCount, canon.FormatRawHex(snap2.ShutterRaw), deltaShutter)
		if snap2.HasMirror {
			fmt.Fprintf(&logBuilder, "Verify Mirror:    %d (raw: %s)\n", snap2.MirrorCount, canon.FormatRawHex(snap2.MirrorRaw))
		}
	}

	if *dumpLog != "" {
		if err := os.WriteFile(*dumpLog, []byte(logBuilder.String()), 0644); err != nil {
			fmt.Fprintf(os.Stderr, "保存日志失败: %v\n", err)
			os.Exit(1)
		}
		fmt.Printf("已将脱敏报告与读取结果保存至: %s\n", *dumpLog)
	}
}

func runInspect(args []string) {
	fs := flag.NewFlagSet("inspect", flag.ExitOnError)
	ip := fs.String("ip", "", "相机在局域网中的 IP 地址 (留空则自动 mDNS 扫描)")
	port := fs.Int("port", ptpip.DefaultPort, "PTP/IP 端口 (默认 15740)")
	timeout := fs.Duration("timeout", 20*time.Second, "连接与通信超时时间")
	dumpLog := fs.String("dump-log", "", "将完整只读探测报告保存到指定文件")
	debug := fs.Bool("debug", false, "打印底层 PTP/IP 十六进制报文日志")
	_ = fs.Parse(args)

	targetIP := strings.TrimSpace(*ip)
	if targetIP == "" {
		fmt.Println("未指定 IP，正在被动扫描局域网内的佳能 Wi-Fi 相机...")
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		cams, err := (ptpip.MDNSDiscoverer{}).Discover(ctx)
		cancel()
		if err != nil || len(cams) == 0 {
			fmt.Fprintln(os.Stderr, "未自动扫描到相机，请通过 --ip 手动指定，例如: airshutter inspect --ip 192.168.31.7")
			os.Exit(1)
		}
		targetIP = cams[0].IP
		fmt.Printf("已发现相机: %s (%s)\n", cams[0].Name, targetIP)
	}

	fmt.Printf("正在连接相机 %s:%d 进行全维度只读探测...\n", targetIP, *port)
	client, info, err := connectAndFetchInfo(targetIP, *port, *timeout, *debug)
	if err != nil {
		fmt.Fprintf(os.Stderr, "连接失败: %v\n", err)
		os.Exit(1)
	}
	defer func() {
		_ = client.CloseSession()
		_ = client.Close()
	}()

	rep, err := canon.InspectCamera(client, info)
	if err != nil {
		fmt.Fprintf(os.Stderr, "探测过程出现部分错误: %v\n", err)
	}

	out := canon.FormatInspectReport(rep)
	fmt.Println()
	fmt.Print(out)

	if *dumpLog != "" {
		if err := os.WriteFile(*dumpLog, []byte(out), 0644); err != nil {
			fmt.Fprintf(os.Stderr, "保存报告失败: %v\n", err)
			os.Exit(1)
		}
		fmt.Printf("已将探测报告保存至: %s\n", *dumpLog)
	}
}

func printSnapshot(title string, info *ptpip.DeviceInfo, snap *canon.CounterSnapshot) {
	fmt.Println()
	fmt.Printf("=== %s ===\n", title)
	fmt.Printf("相机型号:   %s (固件 %s)\n", info.Model, info.DeviceVersion)
	fmt.Printf("序列号:     %s (已脱敏)\n", canon.MaskSerialNumber(info.SerialNumber))
	fmt.Printf("快门次数:   %d\n", snap.ShutterCount)
	fmt.Printf("快门原始帧: %s\n", canon.FormatRawHex(snap.ShutterRaw))
	if snap.HasMirror {
		fmt.Printf("反光板次数: %d\n", snap.MirrorCount)
		fmt.Printf("反光板帧:   %s\n", canon.FormatRawHex(snap.MirrorRaw))
	}
}
