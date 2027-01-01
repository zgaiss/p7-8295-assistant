// p7maphw.c: 仪表地图硬解助手（VPU baseline JPEG 硬解 + G2D 缩放/转 RGB565）。
//
// 独立常驻进程，由 p7assist 守护进程内嵌部署并拉起：
//   - 读 /dev/shm/carservice/ECluster 最新 660x660 Baseline JPEG
//   - 调 libvpu.so.4 硬解成 NV12（设备实测 ~3ms/帧，不占 CPU）
//   - 调 libg2d.so.0.8 缩放到 685x720 并转 RGB565（设备实测 ~5ms/帧）
//   - 成品帧写入 /dev/shm/p7maphw.shm 的 3 槽环形缓冲；p7assist 读走做羽化/UI 合成
//
// 构建：freestanding（不依赖设备 glibc 2.13），只动态依赖 libvpu.so.4 / libg2d.so.0.8，
// 见同目录 build.ps1 / README 说明。共享内存头布局与 instrument/maphw_linux.go 保持一致。
#include "vpu_lib.h"
#include "g2d_min.h"

typedef unsigned char u8;
typedef unsigned short u16;
typedef unsigned int u32;

typedef __builtin_va_list va_list;
#define va_start(ap, last) __builtin_va_start(ap, last)
#define va_arg(ap, type) __builtin_va_arg(ap, type)
#define va_end(ap) __builtin_va_end(ap)

// ---- raw syscalls (ARM EABI) ----
static inline long sc6(long n, long a, long b, long c, long d, long e, long f)
{
	register long r0 __asm__("r0") = a;
	register long r1 __asm__("r1") = b;
	register long r2 __asm__("r2") = c;
	register long r3 __asm__("r3") = d;
	register long r4 __asm__("r4") = e;
	register long r5 __asm__("r5") = f;
	register long r7 __asm__("r7") = n;
	__asm__ volatile("svc #0"
			 : "+r"(r0)
			 : "r"(r1), "r"(r2), "r"(r3), "r"(r4), "r"(r5), "r"(r7)
			 : "memory", "cc");
	return r0;
}
#define sys_exit(code) sc6(1, (code), 0, 0, 0, 0, 0)
#define sys_read(fd, buf, n) sc6(3, (fd), (long)(buf), (n), 0, 0, 0)
#define sys_write(fd, buf, n) sc6(4, (fd), (long)(buf), (n), 0, 0, 0)
#define sys_open(path, flags, mode) sc6(5, (long)(path), (flags), (mode), 0, 0, 0)
#define sys_close(fd) sc6(6, (fd), 0, 0, 0, 0, 0)
#define sys_lseek(fd, off, wh) sc6(19, (fd), (off), (wh), 0, 0, 0)
#define sys_getpid() sc6(20, 0, 0, 0, 0, 0, 0)
#define sys_ioctl(fd, req, arg) sc6(54, (fd), (req), (long)(arg), 0, 0, 0)
#define sys_gettimeofday(tv, tz) sc6(78, (long)(tv), (long)(tz), 0, 0, 0, 0)
#define sys_nanosleep(req, rem) sc6(162, (long)(req), (long)(rem), 0, 0, 0, 0)
#define sys_mmap2(addr, len, prot, flags, fd, pgoff) \
	((void *)sc6(192, (long)(addr), (len), (prot), (flags), (fd), (pgoff)))

static u32 udiv32(u32 n, u32 d)
{
	u32 q = 0, r = 0;
	for (int i = 31; i >= 0; i--) {
		r = (r << 1) | ((n >> i) & 1u);
		if (r >= d) {
			r -= d;
			q |= 1u << i;
		}
	}
	return q;
}
static u32 urem32(u32 n, u32 d) { return n - udiv32(n, d) * d; }

unsigned __aeabi_uidiv(unsigned a, unsigned b) { return udiv32(a, b); }
int __aeabi_idiv(int a, int b)
{
	int neg = 0;
	unsigned ua, ub;
	if (a < 0) { neg = !neg; ua = (unsigned)(-a); } else ua = (unsigned)a;
	if (b < 0) { neg = !neg; ub = (unsigned)(-b); } else ub = (unsigned)b;
	unsigned q = udiv32(ua, ub);
	return neg ? -(int)q : (int)q;
}
struct divmod_res { int q, r; };
struct divmod_res __aeabi_idivmod(int a, int b)
{
	struct divmod_res r;
	r.q = __aeabi_idiv(a, b);
	r.r = a - r.q * b;
	return r;
}
struct udivmod_res { unsigned q, r; };
struct udivmod_res __aeabi_uidivmod(unsigned a, unsigned b)
{
	struct udivmod_res r;
	r.q = udiv32(a, b);
	r.r = a - r.q * b;
	return r;
}

// ---- minimal libc replacements (freestanding) ----
// ARMv7 汇编批量拷贝：ldmia/stmia 一次 16B×2，1MB 拷贝只需数毫秒（C 循环 -O0 太慢）。
void *memcpy(void *d, const void *s, unsigned int n)
{
	u8 *dp = d;
	const u8 *sp = s;
	while (n && (((unsigned long)dp | (unsigned long)sp) & 3)) {
		*dp++ = *sp++;
		n--;
	}
	unsigned int c = n >> 5;
	if (c) {
		__asm__ volatile(
			"1:\n"
			" ldmia %1!, {r3-r6}\n"
			" stmia %0!, {r3-r6}\n"
			" ldmia %1!, {r3-r6}\n"
			" stmia %0!, {r3-r6}\n"
			" subs %2, %2, #1\n"
			" bne 1b\n"
			: "+r"(dp), "+r"(sp), "+r"(c)
			:
			: "r3", "r4", "r5", "r6", "memory", "cc");
		n &= 31;
	}
	while (n--)
		*dp++ = *sp++;
	return d;
}
void *memset(void *d, int c, unsigned int n)
{
	volatile u8 *dp = d;
	while (n--)
		*dp++ = (u8)c;
	return d;
}
int memcmp(const void *a, const void *b, unsigned int n)
{
	const volatile u8 *x = a, *y = b;
	while (n--) {
		if (*x != *y)
			return (int)*x - (int)*y;
		x++;
		y++;
	}
	return 0;
}

static void wr_all(int fd, const void *buf, unsigned int n)
{
	const char *p = buf;
	while (n > 0) {
		long r = sys_write(fd, p, n);
		if (r <= 0)
			break;
		p += r;
		n -= (unsigned int)r;
	}
}

// tiny printf: %s %d %u %x (no width/flags needed here)
static void outf(const char *fmt, ...)
{
	va_list ap;
	va_start(ap, fmt);
	char buf[160];
	int n = 0;
#define FLUSH() do { if (n) { wr_all(1, buf, (unsigned int)n); n = 0; } } while (0)
	for (; *fmt; fmt++) {
		if (*fmt != '%') {
			buf[n++] = *fmt;
			if (n >= 140)
				FLUSH();
			continue;
		}
		fmt++;
		while (*fmt == 'l')
			fmt++;
		char spec = *fmt;
		if (spec == 's') {
			const char *s = va_arg(ap, const char *);
			if (!s)
				s = "(null)";
			while (*s) {
				buf[n++] = *s++;
				if (n >= 140)
					FLUSH();
			}
		} else {
			u32 v;
			int neg = 0;
			if (spec == 'd') {
				int iv = va_arg(ap, int);
				if (iv < 0) {
					neg = 1;
					v = (u32)(-iv);
				} else
					v = (u32)iv;
			} else {
				v = va_arg(ap, u32);
			}
			char tmp[16];
			int tn = 0;
			if (spec == 'x') {
				if (!v)
					tmp[tn++] = '0';
				while (v) {
					tmp[tn++] = "0123456789abcdef"[v & 15];
					v >>= 4;
				}
			} else {
				if (!v)
					tmp[tn++] = '0';
				while (v) {
					u32 q = udiv32(v, 10);
					tmp[tn++] = (char)('0' + (v - q * 10));
					v = q;
				}
			}
			if (neg)
				buf[n++] = '-';
			while (tn > 0)
				buf[n++] = tmp[--tn];
			if (n >= 140)
				FLUSH();
		}
	}
	FLUSH();
	va_end(ap);
}

static u32 now_us(void)
{
	struct { u32 sec, usec; } tv;
	tv.sec = tv.usec = 0;
	sys_gettimeofday(&tv, 0);
	return tv.sec * 1000000u + tv.usec;
}

static u32 unix_sec(void)
{
	struct { u32 sec, usec; } tv;
	tv.sec = tv.usec = 0;
	sys_gettimeofday(&tv, 0);
	return tv.sec;
}

static void sleep_ms(u32 ms)
{
	struct { u32 sec, nsec; } ts;
	ts.sec = udiv32(ms, 1000);
	ts.nsec = urem32(ms, 1000) * 1000000u;
	sys_nanosleep(&ts, 0);
}

// ---- shared memory layout (must match instrument/maphw_linux.go) ----
#define SHM_PATH "/dev/shm/p7maphw.shm"
#define HW_MAGIC 0x504D4857u
#define HW_VER 3u
#define HW_W 685
#define HW_H 720
#define HW_STRIDE 688
#define HW_SLOT_BYTES (HW_STRIDE * HW_H * 2) /* 990720 */
#define HW_SLOT_PITCH ((HW_SLOT_BYTES + 4095u) & ~4095u)
#define HW_SLOTS 3
#define HW_HEADER_BYTES 4096u

#define H_MAGIC 0
#define H_VER 4
#define H_SLOTW 8
#define H_SLOTH 12
#define H_STRIDE 16
#define H_SLOTBYTES 20
#define H_SLOTPITCH 24
#define H_SLOTCOUNT 28
#define H_SEQ 32
#define H_ACTIVE 36
#define H_BEATSEC 40
#define H_PRODPID 44
#define H_STATUS 48 /* 0=init 1=ready 2=fatal */
#define H_FRAMES 52
#define H_PRODBEAT 56
#define H_ERRCODE 60
#define H_UISEQ 68

// 原厂直通 UI 三区（与 mapUiZones 对应）：每区 RGBA/BGRA 32bpp 缓冲，行 stride 按 16B 对齐
#define UI_ZONES 4
#define UI_Z0_BYTES (688 * 60 * 4)
#define UI_Z1_BYTES (600 * 60 * 4)
#define UI_Z2_BYTES (372 * 104 * 4)
#define UI_Z3_BYTES (192 * 68 * 4)
#define UI_SLOT_BYTES (UI_Z0_BYTES + UI_Z1_BYTES + UI_Z2_BYTES + UI_Z3_BYTES)
#define UI_SLOT_PITCH ((UI_SLOT_BYTES + 4095u) & ~4095u)
#define UI_BASE (HW_HEADER_BYTES + HW_SLOTS * HW_SLOT_PITCH)


static u8 *g_shm;

static u32 hw_get(u32 off) { return *(volatile u32 *)(g_shm + off); }
static void hw_set(u32 off, u32 v) { *(volatile u32 *)(g_shm + off) = v; }

// ---- VPU / G2D resources ----
typedef struct {
	int size;
	unsigned long phy_addr;
	unsigned long cpu_addr;
	unsigned long virt_uaddr;
} vpu_mem_desc_t;
int IOGetPhyMem(vpu_mem_desc_t *buff);
int IOFreePhyMem(vpu_mem_desc_t *buff);
unsigned long IOGetVirtMem(vpu_mem_desc_t *buff);
int IOFreeVirtMem(vpu_mem_desc_t *buff);

#define EC_PATH "/dev/shm/carservice/ECluster"
#define EC_BASE 868
#define EC_RING_DEF 4194304u
#define STREAM_BUF_SIZE (256 * 1024)
#define PS_SAVE_SIZE 0x080000
#define MAX_JPEG (1 << 20)

static u8 g_jpg[MAX_JPEG];
static u32 g_failN, g_failLogAt;
static int fail_log_ok(u32 now)
{
	g_failN++;
	if (g_failN <= 3 || now - g_failLogAt >= 2000000u) {
		g_failLogAt = now;
		return 1;
	}
	return 0;
}
static u8 g_win[512 * 1024];

static u32 le32(const u8 *p)
{
	return (u32)p[0] | ((u32)p[1] << 8) | ((u32)p[2] << 16) | ((u32)p[3] << 24);
}

static long pread_at(int fd, u8 *buf, long n, long off)
{
	if (sys_lseek(fd, off, 0) < 0)
		return -1;
	long got = 0;
	while (got < n) {
		long r = sys_read(fd, buf + got, n - got);
		if (r <= 0)
			return -1;
		got += r;
	}
	return got;
}

static long ring_read(int fd, u32 ring, u32 off, u8 *out, long n)
{
	off = urem32(off, ring);
	long first = (long)(ring - off);
	if (first > n)
		first = n;
	if (pread_at(fd, out, first, EC_BASE + (long)off) < 0)
		return -1;
	if (first < n) {
		if (pread_at(fd, out + first, n - first, EC_BASE) < 0)
			return -1;
	}
	return n;
}

static inline int is_pat(const u8 *p, int i)
{
	return p[i] == 0x03 && p[i + 1] == 0x00 && p[i + 2] == 0xaa &&
	       p[i + 3] == 0xaa && p[i + 4] == 0x1d && p[i + 5] == 0xa6 &&
	       p[i + 6] == 0x70 && p[i + 7] == 0x41;
}

// 在窗口 g_win（起点 start、长 win，环内回绕已由 ring_read 处理）里从后往前
// 找最近一条有效 JPEG 记录：u1==u4+12、1024<u4<=200K（太大解不了，留给下一帧）、
// 记录体以 FFD8 开头。找到返回 0 并填 *out_len。
static int scan_win(int fd, u32 ring, u32 start, int win, int *out_len)
{
	for (int i = win - 8; i >= 4; i--) {
		if (!is_pat(g_win, i))
			continue;
		u32 u1 = le32(g_win + i - 4);
		u32 u4 = le32(g_win + i + 8);
		if (u1 != u4 + 12 || u4 <= 1024 || u4 > 200 * 1024)
			continue;
		u32 poff = urem32(start + (u32)i + 12, ring);
		if (ring_read(fd, ring, poff, g_jpg, (long)u4) < 0)
			continue;
		if (g_jpg[0] == 0xff && g_jpg[1] == 0xd8) {
			*out_len = (int)u4;
			return 0;
		}
	}
	return 1;
}

// 返回：0 找到（*out_len）；-2 环里找不到任何有效 JPEG 记录
//
// 先看 wpos 之前 16K/64K/512K 的快速窗口；都没找到时按 512K 一段往回扫遍整个环
// ——导航切换时原厂有时会一次性写很大一段数据（实测 w 一次跳 ~590K），最新记录头
// 落在 512K 之外，只看近窗口会连续 rj=-2（19:23:56 实车踩到，卡约 6 秒）。
static int read_ec_jpeg(int fd, u32 *out_wpos, int *out_len, int force)
{
	u8 h[24];
	(void)force;
	if (pread_at(fd, h, 24, 0) < 0)
		return -2;
	u32 ring = le32(h + 16);
	u32 w = le32(h + 20);
	if (ring < (1u << 20))
		ring = EC_RING_DEF;
	u32 wpos = urem32(w, ring);
	*out_wpos = wpos;
	static const int fast[3] = {16 * 1024, 64 * 1024, 512 * 1024};
	for (int wi = 0; wi < 3; wi++) {
		int win = fast[wi];
		if ((u32)win > ring)
			win = (int)ring;
		u32 start = urem32(wpos + ring - (u32)win, ring);
		if (ring_read(fd, ring, start, g_win, win) < 0)
			return -2;
		if (scan_win(fd, ring, start, win, out_len) == 0)
			return 0;
		if ((u32)win >= ring)
			return -2;
	}
	for (u32 back = 512 * 1024; back < ring;) {
		u32 win = 512 * 1024;
		if (win > ring - back)
			win = ring - back;
		u32 start = urem32(wpos + ring - (back + win), ring);
		if (ring_read(fd, ring, start, g_win, (int)win) < 0)
			return -2;
		if (scan_win(fd, ring, start, (int)win, out_len) == 0)
			return 0;
		back += win;
	}
	return -2;
}

// ---- JPEG full-range → limited-range（给 G2D 用）----
// JPEG/VPU 解出的 YUV 是 full-range（Y 0..255、C 0..255）；G2D 的 YUV→RGB 换算
// 按 BT.601 limited-range（16..235）公式做，直接送进去会把亮度拉满：白天浅色
// 地图整体发白、高光溢出、浅色路网细节全部丢失（实车对比原厂 fb0 可见）。
// 先查表把 YUV 线性压到 limited 范围，G2D 转换后即还原 JPEG 原始色调：
//   Y' = 16 + Y*219/255；C' = 128 + (C-128)*224/255
static const u8 g_y_lut[256] = {
	 16,  17,  18,  19,  19,  20,  21,  22,  23,  24,  25,  25,  26,  27,  28,  29,
	 30,  31,  31,  32,  33,  34,  35,  36,  37,  37,  38,  39,  40,  41,  42,  43,
	 43,  44,  45,  46,  47,  48,  49,  49,  50,  51,  52,  53,  54,  55,  56,  56,
	 57,  58,  59,  60,  61,  62,  62,  63,  64,  65,  66,  67,  68,  68,  69,  70,
	 71,  72,  73,  74,  74,  75,  76,  77,  78,  79,  80,  80,  81,  82,  83,  84,
	 85,  86,  86,  87,  88,  89,  90,  91,  92,  92,  93,  94,  95,  96,  97,  98,
	 98,  99, 100, 101, 102, 103, 104, 104, 105, 106, 107, 108, 109, 110, 110, 111,
	112, 113, 114, 115, 116, 116, 117, 118, 119, 120, 121, 122, 122, 123, 124, 125,
	126, 127, 128, 129, 129, 130, 131, 132, 133, 134, 135, 135, 136, 137, 138, 139,
	140, 141, 141, 142, 143, 144, 145, 146, 147, 147, 148, 149, 150, 151, 152, 153,
	153, 154, 155, 156, 157, 158, 159, 159, 160, 161, 162, 163, 164, 165, 165, 166,
	167, 168, 169, 170, 171, 171, 172, 173, 174, 175, 176, 177, 177, 178, 179, 180,
	181, 182, 183, 183, 184, 185, 186, 187, 188, 189, 189, 190, 191, 192, 193, 194,
	195, 195, 196, 197, 198, 199, 200, 201, 202, 202, 203, 204, 205, 206, 207, 208,
	208, 209, 210, 211, 212, 213, 214, 214, 215, 216, 217, 218, 219, 220, 220, 221,
	222, 223, 224, 225, 226, 226, 227, 228, 229, 230, 231, 232, 232, 233, 234, 235,
};
static const u8 g_c_lut[256] = {
	 16,  16,  17,  18,  19,  20,  21,  22,  23,  23,  24,  25,  26,  27,  28,  29,
	 30,  30,  31,  32,  33,  34,  35,  36,  37,  38,  38,  39,  40,  41,  42,  43,
	 44,  45,  45,  46,  47,  48,  49,  50,  51,  52,  52,  53,  54,  55,  56,  57,
	 58,  59,  59,  60,  61,  62,  63,  64,  65,  66,  67,  67,  68,  69,  70,  71,
	 72,  73,  74,  74,  75,  76,  77,  78,  79,  80,  81,  81,  82,  83,  84,  85,
	 86,  87,  88,  88,  89,  90,  91,  92,  93,  94,  95,  95,  96,  97,  98,  99,
	100, 101, 102, 103, 103, 104, 105, 106, 107, 108, 109, 110, 110, 111, 112, 113,
	114, 115, 116, 117, 117, 118, 119, 120, 121, 122, 123, 124, 124, 125, 126, 127,
	128, 129, 130, 131, 132, 132, 133, 134, 135, 136, 137, 138, 139, 139, 140, 141,
	142, 143, 144, 145, 146, 146, 147, 148, 149, 150, 151, 152, 153, 153, 154, 155,
	156, 157, 158, 159, 160, 161, 161, 162, 163, 164, 165, 166, 167, 168, 168, 169,
	170, 171, 172, 173, 174, 175, 175, 176, 177, 178, 179, 180, 181, 182, 182, 183,
	184, 185, 186, 187, 188, 189, 189, 190, 191, 192, 193, 194, 195, 196, 197, 197,
	198, 199, 200, 201, 202, 203, 204, 204, 205, 206, 207, 208, 209, 210, 211, 211,
	212, 213, 214, 215, 216, 217, 218, 218, 219, 220, 221, 222, 223, 224, 225, 226,
	226, 227, 228, 229, 230, 231, 232, 233, 233, 234, 235, 236, 237, 238, 239, 240,
};

static void nv12_full_to_limited(u8 *base, u32 stride, u32 plane_h, u32 pic_w, u32 pic_h)
{
	u32 y;
	u32 x;
	for (y = 0; y < pic_h; y++) {
		u8 *row = base + y * stride;
		for (x = 0; x < pic_w; x++)
			row[x] = g_y_lut[row[x]];
	}
	u8 *uv = base + stride * plane_h;
	u32 uh = (pic_h + 1u) / 2u;
	for (y = 0; y < uh; y++) {
		u8 *row = uv + y * stride;
		for (x = 0; x < pic_w; x++)
			row[x] = g_c_lut[row[x]];
	}
}

static u32 hash32(const u8 *p, u32 n)
{
	u32 h = 2166136261u;
	for (u32 i = 0; i < n; i++) {
		h ^= p[i];
		h *= 16777619u;
	}
	return h;
}

struct ui_zone_def {
	int x, y, w, h, stride, off;
};
static const struct ui_zone_def g_ui_zones[UI_ZONES] = {
	{1235, 0, 685, 60, 688, 0},
	{1320, 655, 600, 60, 600, UI_Z0_BYTES},
	{1370, 66, 370, 104, 372, UI_Z0_BYTES + UI_Z1_BYTES},
	// 蓝色车道指引（灰卡下方的蓝色车道块+箭头）：原 y 直通区 170 只碰到它顶部 2 行，
	// 只露出"一点蓝"；单列一区完整直通（x 1470..1660, y 164..232）
	{1470, 164, 190, 68, 192, UI_Z0_BYTES + UI_Z1_BYTES + UI_Z2_BYTES},
};

static void *g_ui_handle;
static int g_ui_ok;
static u32 g_fb0_smem;
static struct g2d_buf *g_uibuf[UI_ZONES];

// 用 G2D 把 fb0 上 3 个原厂 UI 直通区 DMA 拷到 g2d 缓冲（fb0 是 uncached 显存，
// CPU 逐像素读要 ~50ms；G2D 拷贝只要 ~1ms）。
static void ui_capture(u32 ui_seq)
{
	if (!g_ui_ok)
		return;
	struct g2d_surface s, d;
	for (int i = 0; i < UI_ZONES; i++) {
		const struct ui_zone_def *z = &g_ui_zones[i];
		memset(&s, 0, sizeof(s));
		memset(&d, 0, sizeof(d));
		s.format = G2D_BGRA8888;
		s.planes[0] = g_fb0_smem;
		s.left = z->x;
		s.top = z->y;
		s.right = z->x + z->w;
		s.bottom = z->y + z->h;
		s.stride = 1920;
		s.width = 1920;
		s.height = 720;
		s.rot = 0;
		d.format = G2D_BGRA8888;
		d.planes[0] = (u32)g_uibuf[i]->buf_paddr;
		d.left = 0;
		d.top = 0;
		d.right = z->w;
		d.bottom = z->h;
		d.stride = z->stride;
		d.width = z->stride;
		d.height = z->h;
		d.rot = 0;
		if (g2d_blit(g_ui_handle, &s, &d) || g2d_finish(g_ui_handle))
			return;
	}
	u32 slot = urem32(ui_seq, 2);
	u8 *up = g_shm + UI_BASE + slot * UI_SLOT_PITCH;
	for (int i = 0; i < UI_ZONES; i++) {
		const struct ui_zone_def *z = &g_ui_zones[i];
		u32 bytes = (u32)(z->stride * z->h * 4);
		memcpy(up + z->off, g_uibuf[i]->buf_vaddr, bytes);
	}
	__sync_synchronize();
	hw_set(H_UISEQ, ui_seq);
}

static void fatal(const char *msg, u32 code)
{
	outf("hwmap: FATAL %s (code %u)\n", msg, code);
	hw_set(H_STATUS, 2);
	hw_set(H_ERRCODE, code);
	sys_exit(1);
}

int main(int argc, char **argv)
{
	(void)argc;
	(void)argv;
	int shmfd = (int)sys_open(SHM_PATH, 2 /*O_RDWR*/, 0);
	if (shmfd < 0) {
		outf("hwmap: open %s failed %d\n", SHM_PATH, shmfd);
		return 1;
	}
	u32 shmsize = HW_HEADER_BYTES + HW_SLOTS * HW_SLOT_PITCH + 2 * UI_SLOT_PITCH;
	g_shm = (u8 *)sys_mmap2(0, shmsize, 3 /*RW*/, 1 /*SHARED*/, shmfd, 0);
	if ((long)g_shm < 0 && (long)g_shm > -4096) {
		outf("hwmap: mmap shm failed %d\n", (int)(long)g_shm);
		return 1;
	}
	if (hw_get(H_MAGIC) != HW_MAGIC || hw_get(H_VER) != HW_VER) {
		outf("hwmap: bad shm header magic=%x ver=%u\n", hw_get(H_MAGIC), hw_get(H_VER));
		return 1;
	}
	hw_set(H_PRODPID, (u32)sys_getpid());
	hw_set(H_STATUS, 0);

	// VPU 初始化
	RetCode ret = vpu_Init(0);
	if (ret != RETCODE_SUCCESS)
		fatal("vpu_Init failed", (u32)ret);
	vpu_versioninfo ver;
	memset(&ver, 0, sizeof(ver));
	if (vpu_GetVersionInfo(&ver) == RETCODE_SUCCESS)
		outf("hwmap: vpu fw=%d.%d.%d_r%d lib=%d.%d.%d\n",
		     ver.fw_major, ver.fw_minor, ver.fw_release, ver.fw_code,
		     ver.lib_major, ver.lib_minor, ver.lib_release);

	vpu_mem_desc_t bs;
	memset(&bs, 0, sizeof(bs));
	bs.size = STREAM_BUF_SIZE;
	if (IOGetPhyMem(&bs))
		fatal("IOGetPhyMem(bs) failed", 1);
	unsigned long bsvirt = IOGetVirtMem(&bs);
	if (bsvirt == 0 || bsvirt == 0xffffffffUL)
		fatal("IOGetVirtMem(bs) failed", 2);

	// 输出帧缓冲：ECluster 固定 660x660 → stride/height 对齐到 16 = 672
	enum { PIC_STRIDE = 672, PIC_HEIGHT = 672 };
	u32 fbsize = (u32)PIC_STRIDE * PIC_HEIGHT * 3 / 2;
	vpu_mem_desc_t vfb;
	memset(&vfb, 0, sizeof(vfb));
	vfb.size = (int)((fbsize + 4095u) & ~4095u);
	if (IOGetPhyMem(&vfb))
		fatal("IOGetPhyMem(fb) failed", 3);
	unsigned long fbvirt = IOGetVirtMem(&vfb);
	if (fbvirt == 0 || fbvirt == 0xffffffffUL)
		fatal("IOGetVirtMem(fb) failed", 4);

	FrameBuffer f;
	memset(&f, 0, sizeof(f));
	f.strideY = PIC_STRIDE;
	f.strideC = PIC_STRIDE / 2;
	f.myIndex = 0;
	f.bufY = (PhysicalAddress)vfb.phy_addr;
	f.bufCb = f.bufY + (PhysicalAddress)(PIC_STRIDE * PIC_HEIGHT);
	f.bufCr = f.bufCb + (PhysicalAddress)((PIC_STRIDE / 2) * (PIC_HEIGHT / 2));

	// G2D 初始化 + RGB565 成品缓冲（stride 688，16B 对齐）
	void *gh = 0;
	ret = g2d_open(&gh);
	if (ret)
		fatal("g2d_open failed", (u32)ret);
	struct g2d_buf *ob = g2d_alloc(HW_SLOT_BYTES, 0);
	if (!ob)
		fatal("g2d_alloc failed", 5);
	g_ui_handle = gh;
	{
		int fbfd = (int)sys_open("/dev/fb0", 0, 0);
		u8 fix[256];
		memset(fix, 0, sizeof(fix));
		if (fbfd >= 0 && sys_ioctl(fbfd, 0x4602, fix) >= 0) {
			// fb_fix_screeninfo.smem_start @16（32-bit ARM）
			g_fb0_smem = *(u32 *)(fix + 16);
			g_ui_ok = 1;
			for (int i = 0; i < UI_ZONES; i++) {
				const struct ui_zone_def *z = &g_ui_zones[i];
				g_uibuf[i] = g2d_alloc(z->stride * z->h * 4, 0);
				if (!g_uibuf[i]) {
					g_ui_ok = 0;
					break;
				}
			}
		}
		if (fbfd >= 0)
			sys_close(fbfd);
		if (!g_ui_ok)
			outf("hwmap: ui capture disabled (fb0 or g2d_alloc)\n");
	}
	struct g2d_surface src, dst;
	memset(&src, 0, sizeof(src));
	memset(&dst, 0, sizeof(dst));
	src.format = G2D_NV12;
	src.planes[0] = (u32)vfb.phy_addr;
	src.planes[1] = (u32)(vfb.phy_addr + (unsigned long)PIC_STRIDE * PIC_HEIGHT);
	src.left = 0;
	src.top = 0;
	src.right = 660;
	src.bottom = 660;
	src.stride = PIC_STRIDE;
	src.width = PIC_STRIDE;
	src.height = PIC_HEIGHT;
	src.rot = 0;
	dst.format = G2D_RGB565;
	dst.planes[0] = (u32)ob->buf_paddr;
	dst.left = 0;
	dst.top = 0;
	dst.right = HW_W;
	dst.bottom = HW_H;
	dst.stride = HW_STRIDE;
	dst.width = HW_STRIDE;
	dst.height = HW_H;
	dst.rot = 0;

	int ecfd = (int)sys_open(EC_PATH, 0, 0);
	if (ecfd < 0)
		fatal("open ECluster failed", 6);

	u32 seq = 0, lastHash = 0, lastLen = 0;
	u32 lastProdBeat = 0, lastBeat = 0;
	u32 totalFrames = 0, statFrames = 0, statDecUs = 0, statG2dUs = 0, statCopyUs = 0;
	u32 statAt = now_us();
	u32 activePrev = 0;
	u32 lastDecAt = 0;
	u32 uiSeq = 0, lastUiAt = 0;
	u32 dbgAt = 0;
	int readFailN = 0;
	hw_set(H_STATUS, 1);
	hw_set(H_PRODBEAT, 0);
	outf("hwmap: ready shm=%x\n", (u32)(unsigned long)g_shm);

	for (;;) {
		u32 now = now_us();
		u32 unow = unix_sec();
		if (unow != lastProdBeat) {
			lastProdBeat = unow;
			hw_set(H_PRODBEAT, unow);
		}
		// 消费者心跳：daemon 退出/热重启 5 秒未更新则自退，避免孤儿进程
		u32 beat = hw_get(H_BEATSEC);
		if (beat != lastBeat)
			lastBeat = beat;
		if (beat != 0 && (int)(unow - beat) > 5) {
			outf("hwmap: consumer heartbeat timeout, exit\n");
			break;
		}
		if (hw_get(H_ACTIVE) == 0) {
			activePrev = 0;
			lastLen = 0; // 重新激活时强制解一帧
			sleep_ms(100);
			continue;
		}
		int force = 0;
		if (!activePrev) {
			activePrev = 1;
			lastLen = 0;
			force = 1;
		}
		if (g_ui_ok && (lastUiAt == 0 || now - lastUiAt >= 100000u)) {
			lastUiAt = now;
			ui_capture(++uiSeq);
		}
		if (lastDecAt && now - lastDecAt < 150000u) { // 最少间隔 150ms，防止越界刷帧
			sleep_ms(40);
			continue;
		}
		u32 wpos = 0;
		int jlen = 0;
		int rj = read_ec_jpeg(ecfd, &wpos, &jlen, force);
		u32 h = 0;
		int same = -1;
		if (rj == 0 && jlen > 0) {
			h = hash32(g_jpg, (u32)jlen);
			same = ((int)lastLen == jlen && lastHash == h) ? 1 : 0;
		}
		if (now - dbgAt >= 3000000u) {
			dbgAt = now;
			outf("hwmap: dbg rj=%d jlen=%d same=%d wpos=%u lastLen=%d failN=%d\n",
			     rj, jlen, same, wpos, (int)lastLen, readFailN);
		}
		if (rj != 0 || jlen <= 0) {
			readFailN++;
			if (readFailN >= 40) { // 连续 ~6 秒读不到：重开 ECluster（防原厂重建文件后旧 fd 失效）
				outf("hwmap: read failed rj=%d x%d, reopen ECluster\n", rj, readFailN);
				if (ecfd >= 0)
					sys_close(ecfd);
				ecfd = (int)sys_open(EC_PATH, 0, 0);
				readFailN = 0;
			}
			lastDecAt = now; // 这轮没读到完整记录：150ms 后再重试
			sleep_ms(40);
			continue;
		}
		readFailN = 0;
		if (same) {
			lastDecAt = now; // 已是上次成功解出的帧：150ms 后再看环里有没有新内容
			sleep_ms(60);
			continue;
		}
		lastDecAt = now;
		// 注意：lastHash/lastLen 只在整帧成功解码并写入共享槽之后才更新。
		// 以前在解码前就记录，若这次读到半帧/解码失败，同内容的重试会被当成
		// 「已处理」永远跳过 → 画面卡在旧帧直到地图再次变化（2027-01-01 实车）。

		u32 t0 = now_us();
		// ---- 每帧独立 open/close 解码器：避免流式 bitstream 环形回绕状态 ----
		DecOpenParam op;
		memset(&op, 0, sizeof(op));
		op.bitstreamFormat = STD_MJPG;
		op.bitstreamBuffer = (PhysicalAddress)bs.phy_addr;
		op.bitstreamBufferSize = STREAM_BUF_SIZE;
		op.pBitStream = (Uint8 *)bsvirt;
		op.reorderEnable = 1;
		op.chromaInterleave = 1;
		op.mjpg_thumbNailDecEnable = 0;
		op.mapType = LINEAR_FRAME_MAP;
		op.tiled2LinearEnable = 0;
		op.bitstreamMode = 1;
		op.jpgLineBufferMode = 0;
		op.psSaveBuffer = 0;
		op.psSaveBufferSize = PS_SAVE_SIZE;
		DecHandle dh = 0;
		ret = vpu_DecOpen(&dh, &op);
		if (ret != RETCODE_SUCCESS) {
			if (fail_log_ok(now_us())) outf("hwmap: DecOpen failed %d\n", (int)ret);
			sleep_ms(100);
			continue;
		}
		PhysicalAddress rd = 0, wr = 0;
		Uint32 room = 0;
		ret = vpu_DecGetBitstreamBuffer(dh, &rd, &wr, &room);
		u32 off = (u32)(wr - (PhysicalAddress)bs.phy_addr);
		if (ret != RETCODE_SUCCESS || off + (u32)jlen > STREAM_BUF_SIZE) {
			if (fail_log_ok(now_us())) outf("hwmap: GetBitstreamBuffer failed ret=%d off=%u room=%u\n",
			     (int)ret, off, (u32)room);
			vpu_DecClose(dh);
			sleep_ms(100);
			continue;
		}
		memcpy((void *)(bsvirt + off), g_jpg, (u32)jlen);
		vpu_DecUpdateBitstreamBuffer(dh, (Uint32)jlen);
		vpu_DecUpdateBitstreamBuffer(dh, 0);

		DecInitialInfo info;
		memset(&info, 0, sizeof(info));
		ret = vpu_DecGetInitialInfo(dh, &info);
		if (ret != RETCODE_SUCCESS || info.picWidth > PIC_STRIDE ||
		    info.picHeight > PIC_HEIGHT || info.picWidth <= 0 ||
		    info.picHeight <= 0) {
			if (fail_log_ok(now_us())) outf("hwmap: InitialInfo failed ret=%d w=%d h=%d err=%x\n",
			     (int)ret, info.picWidth, info.picHeight, (u32)info.errorcode);
			vpu_DecClose(dh);
			sleep_ms(100);
			continue;
		}
		int picw = info.picWidth, pich = info.picHeight;
		DecBufInfo bufinfo;
		memset(&bufinfo, 0, sizeof(bufinfo));
		bufinfo.maxDecFrmInfo.maxMbX = PIC_STRIDE / 16;
		bufinfo.maxDecFrmInfo.maxMbY = PIC_HEIGHT / 16;
		bufinfo.maxDecFrmInfo.maxMbNum = PIC_STRIDE * PIC_HEIGHT / 256;
		vpu_DecRegisterFrameBuffer(dh, &f, 1, PIC_STRIDE, &bufinfo);
		int zero = 0, rstride = PIC_STRIDE;
		vpu_DecGiveCommand(dh, SET_ROTATION_ANGLE, &zero);
		vpu_DecGiveCommand(dh, SET_MIRROR_DIRECTION, &zero);
		vpu_DecGiveCommand(dh, SET_ROTATOR_STRIDE, &rstride);
		vpu_DecGiveCommand(dh, SET_ROTATOR_OUTPUT, &f);
		DecParam dp;
		memset(&dp, 0, sizeof(dp));
		int loops = 0;
		ret = vpu_DecStartOneFrame(dh, &dp);
		while (ret == RETCODE_SUCCESS && vpu_IsBusy()) {
			vpu_WaitForInt(50);
			if (++loops > 100)
				break;
		}
		DecOutputInfo outi;
		memset(&outi, 0, sizeof(outi));
		if (ret == RETCODE_SUCCESS)
			ret = vpu_DecGetOutputInfo(dh, &outi);
		vpu_DecClose(dh);
		if (ret != RETCODE_SUCCESS || !(outi.decodingSuccess & 1)) {
			if (fail_log_ok(now_us())) outf("hwmap: decode failed ret=%d succ=%x loops=%d\n",
			     (int)ret, (u32)outi.decodingSuccess, loops);
			sleep_ms(100);
			continue;
		}
		u32 t1 = now_us();

		// 色调修正：JPEG 的 full-range YUV → G2D 期待的 limited-range（见 nv12_full_to_limited）
		nv12_full_to_limited((u8 *)fbvirt, PIC_STRIDE, PIC_HEIGHT, (u32)picw, (u32)pich);
		__sync_synchronize();

		// G2D: NV12(picw x pich, stride 672) → RGB565(685x720, stride 688)
		src.right = picw;
		src.bottom = pich;
		ret = g2d_blit(gh, &src, &dst);
		int ret2 = g2d_finish(gh);
		u32 t2 = now_us();
		if (ret || ret2) {
			if (fail_log_ok(now_us())) outf("hwmap: g2d blit=%d finish=%d\n", (int)ret, ret2);
			sleep_ms(100);
			continue;
		}

		// 写共享槽（保留 688 stride，Go 侧按行拷成 685 紧凑帧）
		u32 slot = urem32(seq, HW_SLOTS);
		u8 *sp = g_shm + HW_HEADER_BYTES + slot * HW_SLOT_PITCH;
		memcpy(sp, ob->buf_vaddr, HW_SLOT_BYTES);
		__sync_synchronize();
		seq++;
		lastHash = h;
		lastLen = (u32)jlen;
		hw_set(H_SEQ, seq);
		hw_set(H_FRAMES, ++totalFrames);
		u32 t3 = now_us();

		statFrames++;
		statDecUs += t1 - t0;
		statG2dUs += t2 - t1;
		statCopyUs += t3 - t2;
		if (t3 - statAt >= 5000000u && statFrames > 0) {
			u32 qd = udiv32(statDecUs, statFrames);
			u32 qg = udiv32(statG2dUs, statFrames);
			u32 qc = udiv32(statCopyUs, statFrames);
			outf("hwmap: %us 解码 %u 帧 平均 dec=%uus g2d=%uus copy=%uus\n",
			     udiv32(t3 - statAt, 1000000u), statFrames, qd, qg, qc);
			statAt = t3;
			statFrames = 0;
			statDecUs = statG2dUs = statCopyUs = 0;
		}
		sleep_ms(60);
	}

	// 正常退出：清理并把 status 标 0（不可回收的资源由进程退出统一释放）
	hw_set(H_STATUS, 0);
	hw_set(H_PRODPID, 0);
	if (gh)
		g2d_close(gh);
	if (ecfd >= 0)
		sys_close(ecfd);
	return 0;
}

__asm__(
".text\n"
".global _start\n"
".type _start,%function\n"
"_start:\n"
"  ldr r0,[sp]\n"
"  add r1,sp,#4\n"
"  bl main\n"
"  mov r7,#1\n"
"  svc #0\n"
".size _start,.-_start\n");
