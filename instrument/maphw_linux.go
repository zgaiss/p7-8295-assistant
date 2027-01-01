//go:build linux

package main

// 地图硬解助手（p7maphw）的进程/共享内存管理。
//
// 链路：p7assist 内嵌 p7maphw（instrument/hw/p7maphw，VPU 硬解 JPEG + G2D 缩转 RGB565），
// 启动时释放到 /data/p7assist/p7maphw 并拉起子进程；助手把成品 565 帧写进
// /dev/shm/p7maphw.shm 的 3 槽环形缓冲，Go 侧 ecmap 消费者读走做羽化后照常上屏。
// 共享内存头布局必须与 instrument/hw/p7maphw.c 保持一致。

import (
	"bufio"
	_ "embed"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"
)

//go:embed hw/p7maphw
var hwHelperBin []byte

const (
	hwShmPath = "/dev/shm/p7maphw.shm"

	hwMagic = 0x504D4857 // "PMHW" 小端字节序
	hwVer   = 3

	hwSlotW      = 685
	hwSlotH      = 720
	hwSlotStride = 688 // G2D 目标 stride（16B 对齐）
	hwSlotBytes  = hwSlotStride * hwSlotH * 2
	hwSlotPitch  = (hwSlotBytes + 4095) &^ 4095
	hwSlotCount  = 3
	hwHeaderLen  = 4096

	// 原厂直通 UI 三区（与 helper 的 ui_zone_def 对应，G2D 从 fb0 拷到共享内存）
	hwUiZ0Bytes   = 688 * 60 * 4
	hwUiZ1Bytes   = 600 * 60 * 4
	hwUiZ2Bytes   = 372 * 104 * 4
	hwUiZ3Bytes   = 192 * 68 * 4 // 蓝色车道指引区（与 helper 的 UI_Z3_BYTES 对应）
	hwUiSlotBytes = hwUiZ0Bytes + hwUiZ1Bytes + hwUiZ2Bytes + hwUiZ3Bytes
	hwUiSlotPitch = (hwUiSlotBytes + 4095) &^ 4095
	hwUiBase      = hwHeaderLen + hwSlotCount*hwSlotPitch
)

// 共享内存头偏移（uint32）
const (
	hwOffMagic    = 0
	hwOffVer      = 4
	hwOffSlotW    = 8
	hwOffSlotH    = 12
	hwOffStride   = 16
	hwOffBytes    = 20
	hwOffPitch    = 24
	hwOffCount    = 28
	hwOffSeq      = 32
	hwOffActive   = 36
	hwOffBeat     = 40
	hwOffProdPid  = 44
	hwOffStatus   = 48
	hwOffFrames   = 52
	hwOffProdBeat = 56
	hwOffErrCode  = 60
	hwOffUiSeq    = 68
)

type hwMapState struct {
	mem   []byte
	file  *os.File
	cmd   *exec.Cmd
	pid   int
	owner *log.Logger
}

var hwMap hwMapState

func hwPtr(off int) *uint32 {
	return (*uint32)(unsafe.Pointer(&hwMap.mem[off]))
}

func hwLoad(off int) uint32 { return atomic.LoadUint32(hwPtr(off)) }
func hwStore(off int, v uint32) {
	if hwMap.mem != nil {
		atomic.StoreUint32(hwPtr(off), v)
	}
}

// hwmapStart 释放并拉起地图硬解助手；失败只记日志（ecmap 会回落软件解码）。
func hwmapStart(dir string, lg *log.Logger) {
	if hwMap.mem != nil {
		return
	}
	hwMap.owner = lg
	helper := filepath.Join(dir, "p7maphw")
	if err := ensureHwHelper(helper); err != nil {
		lg.Printf("hwmap: 释放助手失败: %v（地图走软件解码）", err)
		return
	}
	total := hwHeaderLen + hwSlotCount*hwSlotPitch + 2*hwUiSlotPitch
	f, err := os.OpenFile(hwShmPath, os.O_RDWR|os.O_CREATE, 0666)
	if err != nil {
		lg.Printf("hwmap: 打开共享内存失败: %v（地图走软件解码）", err)
		return
	}
	if err := f.Truncate(int64(total)); err != nil {
		lg.Printf("hwmap: 截断共享内存失败: %v（地图走软件解码）", err)
		f.Close()
		return
	}
	mem, err := syscall.Mmap(int(f.Fd()), 0, total, syscall.PROT_READ|syscall.PROT_WRITE, syscall.MAP_SHARED)
	if err != nil {
		lg.Printf("hwmap: mmap 共享内存失败: %v（地图走软件解码）", err)
		f.Close()
		return
	}
	hwMap.mem = mem
	hwMap.file = f

	// 若上一任助手还活着（热重启/daemon exec 场景），先杀掉再从干净头开始
	oldPid := int(hwLoad(hwOffProdPid))
	if oldPid > 0 {
		_ = syscall.Kill(oldPid, syscall.SIGTERM)
		for i := 0; i < 10; i++ {
			if err := syscall.Kill(oldPid, 0); err != nil {
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
		_ = syscall.Kill(oldPid, syscall.SIGKILL)
	}
	for i := 0; i < hwHeaderLen; i++ {
		hwMap.mem[i] = 0
	}
	hwStore(hwOffMagic, hwMagic)
	hwStore(hwOffVer, hwVer)
	hwStore(hwOffSlotW, hwSlotW)
	hwStore(hwOffSlotH, hwSlotH)
	hwStore(hwOffStride, hwSlotStride)
	hwStore(hwOffBytes, hwSlotBytes)
	hwStore(hwOffPitch, hwSlotPitch)
	hwStore(hwOffCount, hwSlotCount)
	hwStore(hwOffBeat, uint32(time.Now().Unix()))

	cmd := exec.Command(helper)
	pr, pw, err := os.Pipe()
	if err != nil {
		lg.Printf("hwmap: 建管道失败: %v", err)
	} else {
		cmd.Stdout = pw
		cmd.Stderr = pw
	}
	if err := cmd.Start(); err != nil {
		lg.Printf("hwmap: 启动助手失败: %v（地图走软件解码）", err)
		if pw != nil {
			pw.Close()
			pr.Close()
		}
		hwmapUnmap()
		return
	}
	if pw != nil {
		pw.Close()
		go func() {
			sc := bufio.NewScanner(pr)
			sc.Buffer(make([]byte, 4096), 64*1024)
			for sc.Scan() {
				lg.Printf("%s", sc.Text())
			}
			pr.Close()
		}()
	}
	hwMap.cmd = cmd
	hwMap.pid = cmd.Process.Pid
	go func(c *exec.Cmd) {
		err := c.Wait()
		if err != nil {
			lg.Printf("hwmap: 助手退出: %v", err)
		} else {
			lg.Printf("hwmap: 助手正常退出")
		}
	}(cmd)
}

// ensureHwHelper 把内嵌的助手二进制释放到 /data/p7assist/p7maphw（内容相同不重写）。
func ensureHwHelper(dst string) error {
	if cur, err := os.ReadFile(dst); err == nil && len(cur) == len(hwHelperBin) && string(cur) == string(hwHelperBin) {
		return nil
	}
	tmp := dst + ".tmp"
	if err := os.WriteFile(tmp, hwHelperBin, 0755); err != nil {
		return err
	}
	if err := os.Chmod(tmp, 0755); err != nil {
		os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, dst); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}

func hwmapUnmap() {
	if hwMap.mem != nil {
		syscall.Munmap(hwMap.mem)
		hwMap.mem = nil
	}
	if hwMap.file != nil {
		hwMap.file.Close()
		hwMap.file = nil
	}
}

func hwmapStop() {
	if hwMap.cmd != nil && hwMap.cmd.Process != nil {
		_ = hwMap.cmd.Process.Signal(syscall.SIGTERM)
	}
	hwmapUnmap()
	hwMap.cmd = nil
}

func hwmapReady() bool {
	return hwMap.mem != nil && hwLoad(hwOffMagic) == hwMagic && hwLoad(hwOffVer) == hwVer && hwLoad(hwOffStatus) == 1
}

func hwmapStatus() uint32 {
	if hwMap.mem == nil {
		return 2
	}
	return hwLoad(hwOffStatus)
}

func hwmapErrCode() uint32 {
	if hwMap.mem == nil {
		return 0
	}
	return hwLoad(hwOffErrCode)
}

func hwmapProdBeat() uint32 {
	if hwMap.mem == nil {
		return 0
	}
	return hwLoad(hwOffProdBeat)
}

func hwmapSetActive(v bool) {
	var n uint32
	if v {
		n = 1
	}
	if hwMap.mem != nil && hwLoad(hwOffActive) != n {
		hwStore(hwOffActive, n)
	}
}

var hwLastBeat int64

func hwmapBeat() {
	if hwMap.mem == nil {
		return
	}
	sec := time.Now().Unix()
	if sec != hwLastBeat {
		hwLastBeat = sec
		hwStore(hwOffBeat, uint32(sec))
	}
}

// hwmapPoll 返回最新成品帧所在共享槽（688 stride RGB565）及帧号。
func hwmapPoll() ([]byte, uint32, bool) {
	if hwMap.mem == nil {
		return nil, 0, false
	}
	seq := hwLoad(hwOffSeq)
	if seq == 0 {
		return nil, 0, false
	}
	// helper 写槽用写前 0-based seq：第 N 帧（H_SEQ=N）写入槽 (N-1)%count，
	// 读完再自增 H_SEQ。所以读最新帧对应槽 (seq-1)%count。
	// （原来写的是 seq%count，永远读到上一帧的槽：地图静止只解一帧时就更明显——
	// 最新帧在槽 0、读的是槽 1 的升级前旧帧，2.25.40 白天色调修复被旧帧盖住。）
	slot := int((seq + hwSlotCount - 1) % hwSlotCount)
	off := hwHeaderLen + slot*hwSlotPitch
	if off+hwSlotBytes > len(hwMap.mem) {
		return nil, 0, false
	}
	return hwMap.mem[off : off+hwSlotBytes], seq, true
}

// hwmapUIPoll 返回原厂直通 UI 三区的最新 G2D 拷贝槽（BGRA 紧凑布局）及序号。
func hwmapUIPoll() ([]byte, uint32, bool) {
	if hwMap.mem == nil {
		return nil, 0, false
	}
	seq := hwLoad(hwOffUiSeq)
	if seq == 0 {
		return nil, 0, false
	}
	slot := int(seq & 1)
	off := hwUiBase + slot*hwUiSlotPitch
	if off+hwUiSlotBytes > len(hwMap.mem) {
		return nil, 0, false
	}
	return hwMap.mem[off : off+hwUiSlotBytes], seq, true
}
