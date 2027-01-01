# p7maphw — 仪表地图硬解助手

`p7maphw.c` 是一个 freestanding 的 ARM32 可执行文件（不依赖设备 glibc 2.13），
只动态链接仪表固件自带的 `libvpu.so.4` 与 `libg2d.so.0.8`：

- 读 `/dev/shm/carservice/ECluster` 最新 Baseline JPEG（660×660）
- VPU 硬解为 NV12
- G2D 缩放到 685×720 并转 RGB565
- 写 `/dev/shm/p7maphw.shm` 的 3 槽环形缓冲；并用 G2D 把 fb0 上 3 个原厂直通 UI 区
  DMA 拷到共享内存供 p7assist 后台扫描
- 由 p7assist（`instrument/maphw_linux.go`）内嵌并通过 `go:embed` 释放到
  `/data/p7assist/p7maphw` 后拉起；消费者心跳（共享内存 `H_BEATSEC`）超时 5s 自退。

## 重新编译

仓库里已提交预编译的 `instrument/hw/p7maphw`（`build-all.sh` / `build_version.py`
直接嵌入它，不需要 Zig）。修改 `p7maphw.c` 后按下面步骤重建并提交新二进制。

依赖（仅构建时需要，不进仓库）：

- Zig 0.13.0（`zig.exe` / `zig`，自带 clang + lld）
- 设备上的 `libvpu.so.4`、`libg2d.so.0.8`（或同型号固件对应库）
- NXP imx-vpu 源码头 `vpu_lib.h`（5.4.28~5.4.39 布局兼容，放在 `-I` 里）

```sh
ZIG=zig  # 或 tools/zig/zig-windows-x86_64-0.13.0/zig.exe
ZIG_LOCAL_CACHE_DIR=$PWD/tools/zig/cache ZIG_GLOBAL_CACHE_DIR=$PWD/tools/zig/cache \
  $ZIG cc -target arm-linux-gnueabi -O0 -mcpu=cortex_a9 -mfloat-abi=soft \
  -ffreestanding -fno-builtin -fPIC -fno-stack-protector \
  -I tools/imx-vpu-hdr/extract/imx-vpu-5.4.39.3 -I instrument/hw \
  -c instrument/hw/p7maphw.c -o instrument/hw/p7maphw.o

$ZIG ld.lld --entry _start -z stack-size=16777216 --image-base=65536 \
  --eh-frame-hdr -znow -m armelf_linux_eabi \
  --dynamic-linker=/lib/ld-linux.so.3 \
  -o instrument/hw/p7maphw instrument/hw/p7maphw.o \
  tools/hwlibs/libvpu.so.4 tools/hwlibs/libg2d.so.0.8 --allow-shlib-undefined
rm -f instrument/hw/p7maphw.o
```

说明：Zig 0.13 的 `cc` 优化（-O1/-O2）在 Windows 上编译本文件会崩，所以固定用 `-O0`
并把热循环（memcpy 等）手写成汇编/位运算；连接时直接调 `zig ld.lld` 是因为 `zig cc`
驱动会吞掉 `--dynamic-linker`，导致 ELF 没有 PT_INTERP。

共享内存头布局与 `instrument/maphw_linux.go` 的 `hwOff*` 常量一一对应，改动任一侧需同步。
