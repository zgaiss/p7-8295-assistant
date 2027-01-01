/* Minimal NXP G2D API (libg2d.so.0.8) declarations for the map prototype. */
#ifndef P7_G2D_MIN_H
#define P7_G2D_MIN_H

typedef enum {
	G2D_RGB565 = 0,
	G2D_RGBA8888 = 1,
	G2D_RGBX8888 = 2,
	G2D_BGRA8888 = 3,
	G2D_BGRX8888 = 4,
	G2D_BGR565 = 5,
	G2D_NV12 = 20,
	G2D_I420 = 21,
	G2D_YV12 = 22,
	G2D_NV21 = 23,
	G2D_YUYV = 24,
	G2D_YVYU = 25,
	G2D_UYVY = 26,
	G2D_VYUY = 27,
	G2D_NV16 = 28,
	G2D_NV61 = 29,
} g2d_format;

struct g2d_surface {
	int format;                 /* g2d_format */
	unsigned int planes[3];     /* physical addresses: RGB->plane0; NV12->Y,UV */
	int left;
	int top;
	int right;
	int bottom;
	int stride;                 /* in pixels */
	int width;
	int height;
	int blendfunc;
	int global_alpha;
	int clrcolor;
	int rot;
};

struct g2d_buf {
	void *buf_handle;
	void *buf_vaddr;
	int buf_paddr;
	int buf_size;
};

int g2d_open(void **handle);
int g2d_close(void *handle);
int g2d_blit(void *handle, struct g2d_surface *src, struct g2d_surface *dst);
int g2d_finish(void *handle);
int g2d_flush(void *handle);
int g2d_enable(void *handle, int cap);
int g2d_disable(void *handle, int cap);
struct g2d_buf *g2d_alloc(int size, int cacheable);
int g2d_free(struct g2d_buf *buf);

#endif
