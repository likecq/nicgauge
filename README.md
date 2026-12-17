# nicgauge

Windows 网速测试工具，用来做带宽测试、上下行测速和网络测速。程序自动选择当前正在上网的网卡，用这块网卡的 64 位收发字节计算上传速度和下载速度。

界面上的大数字是网卡速度。程序自己读到的 HTTP 字节只作对照，两者的差距主要是 TCP/IP 头部。适合想核对真实网速、而不是只看网页测速结果的人。英文检索可以按 network speed test、bandwidth test、upload download speed 找到。

![效果图](效果图.png)

## 下载

在 [Releases](https://github.com/likecq/nicgauge/releases) 下载 `nicgauge.exe`，双击即可运行。只支持 64 位 Windows。

## 测速方式

- 按系统默认路由选择网卡，并把连接绑到该网卡的 IPv4
- 不使用系统代理，强制 HTTP/1.1
- 预热 2 秒不计入结果，之后下行、上行各测 10 秒
- 测速地址已经打进程序，不需要另放配置文件

这些地址是公开的大文件下载点，用来把链路跑满。部分链接带有时效，过期后可以改 `endpoints.json` 再编译。

## 编译

需要 Go 1.20 或更高版本。

```text
set GOOS=windows
set GOARCH=amd64
set CGO_ENABLED=0
go build -ldflags "-s -w -H windowsgui" -o nicgauge.exe .
```

必须编译成 `amd64`。32 位程序读到的网卡计数结构体布局不同，速度会算错。

## 许可

[MIT](LICENSE)
