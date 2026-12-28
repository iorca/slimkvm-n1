#define _GNU_SOURCE
#include <errno.h>
#include <fcntl.h>
#include <pthread.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/uio.h>
#include <time.h>
#include <turbojpeg.h>
#include <unistd.h>
#include <x264.h>

static double monotonic_ms(void) {
    struct timespec ts;
    clock_gettime(CLOCK_MONOTONIC, &ts);
    return (double)ts.tv_sec * 1000.0 + (double)ts.tv_nsec / 1e6;
}

static int read_exact_fd(int fd, uint8_t *buf, size_t n) {
    size_t got = 0;
    while (got < n) {
        ssize_t r = read(fd, buf + got, n - got);
        if (r < 0) {
            if (errno == EINTR) continue;
            return -1;
        }
        if (r == 0) return -1;
        got += (size_t)r;
    }
    return 0;
}

static int write_exact_fd(int fd, const uint8_t *buf, size_t n) {
    size_t put = 0;
    while (put < n) {
        ssize_t w = write(fd, buf + put, n - put);
        if (w < 0) {
            if (errno == EINTR) continue;
            return -1;
        }
        if (w == 0) return -1;
        put += (size_t)w;
    }
    return 0;
}

typedef struct {
    uint8_t *y_buf;
    uint8_t *u_buf;
    uint8_t *v_buf;
    uint8_t *u420_buf;
    uint8_t *v420_buf;
    int width;
    int height;
    int subsamp;
    int y_stride;
    int uv_stride;
    int uv420_stride;
    int alloc_w;
    int alloc_h;
    int alloc_subsamp;
    int force_idr;
    int valid;
    int state; /* 0 = FREE, 1 = DECODING, 2 = READY */
    uint64_t seq;
} YUVSlot;

static void free_slot(YUVSlot *s) {
    free(s->y_buf); s->y_buf = NULL;
    free(s->u_buf); s->u_buf = NULL;
    free(s->v_buf); s->v_buf = NULL;
    free(s->u420_buf); s->u420_buf = NULL;
    free(s->v420_buf); s->v420_buf = NULL;
    s->alloc_w = 0;
    s->alloc_h = 0;
    s->valid = 0;
}

static int ensure_slot(YUVSlot *s, int w, int h, int subsamp) {
    int w2 = w & ~1;
    int h2 = h & ~1;
    if (w2 < 16 || h2 < 16) return -1;
    if (s->y_buf && s->alloc_w == w && s->alloc_h == h && s->alloc_subsamp == subsamp) {
        s->width = w2;
        s->height = h2;
        s->subsamp = subsamp;
        return 0;
    }
    free_slot(s);

    s->y_stride = (w + 63) & ~63;
    int uv_w = (subsamp == TJSAMP_444) ? w : (w + 1) / 2;
    int uv_h = (subsamp == TJSAMP_420) ? (h + 1) / 2 : h;
    s->uv_stride = (uv_w + 63) & ~63;
    s->uv420_stride = ((w2 / 2) + 63) & ~63;

    if (posix_memalign((void **)&s->y_buf, 64, (size_t)s->y_stride * (size_t)(h + 16)) != 0 ||
        posix_memalign((void **)&s->u_buf, 64, (size_t)s->uv_stride * (size_t)(uv_h + 16)) != 0 ||
        posix_memalign((void **)&s->v_buf, 64, (size_t)s->uv_stride * (size_t)(uv_h + 16)) != 0) {
        return -1;
    }
    if (subsamp == TJSAMP_GRAY) {
        memset(s->u_buf, 0x80, (size_t)s->uv_stride * (size_t)(uv_h + 16));
        memset(s->v_buf, 0x80, (size_t)s->uv_stride * (size_t)(uv_h + 16));
    } else if (subsamp == TJSAMP_444) {
        if (posix_memalign((void **)&s->u420_buf, 64, (size_t)s->uv420_stride * (size_t)(h2 / 2 + 8)) != 0 ||
            posix_memalign((void **)&s->v420_buf, 64, (size_t)s->uv420_stride * (size_t)(h2 / 2 + 8)) != 0) {
            return -1;
        }
    }

    s->alloc_w = w;
    s->alloc_h = h;
    s->alloc_subsamp = subsamp;
    s->width = w2;
    s->height = h2;
    s->subsamp = subsamp;
    return 0;
}

static int decode_into_slot(tjhandle tj, const uint8_t *jbuf, unsigned long jlen, int force_idr, YUVSlot *s) {
    int w = 0, h = 0, subsamp = 0, cs = 0;
    if (tjDecompressHeader3(tj, jbuf, jlen, &w, &h, &subsamp, &cs) < 0) {
        return -1;
    }
    if (ensure_slot(s, w, h, subsamp) < 0) {
        return -1;
    }
    uint8_t *planes[3] = { s->y_buf, s->u_buf, s->v_buf };
    int strides[3] = { s->y_stride, s->uv_stride, s->uv_stride };
    if (subsamp == TJSAMP_GRAY) {
        planes[1] = NULL;
        planes[2] = NULL;
    }
    if (tjDecompressToYUVPlanes(tj, jbuf, jlen, planes, w, strides, h, TJFLAG_FASTDCT | TJFLAG_FASTUPSAMPLE) < 0) {
        return -1;
    }
    if (subsamp == TJSAMP_444) {
        int cw = s->width / 2;
        int ch = s->height / 2;
        for (int y = 0; y < ch; y++) {
            const uint8_t *su = s->u_buf + (y * 2) * s->uv_stride;
            const uint8_t *sv = s->v_buf + (y * 2) * s->uv_stride;
            uint8_t *du = s->u420_buf + y * s->uv420_stride;
            uint8_t *dv = s->v420_buf + y * s->uv420_stride;
            for (int x = 0; x < cw; x++) {
                du[x] = su[x * 2];
                dv[x] = sv[x * 2];
            }
        }
    }
    s->force_idr = force_idr;
    s->valid = 1;
    return 0;
}

typedef struct {
    x264_t *enc;
    int width;
    int height;
    int fps;
    int base_qp;
    int cur_qp;
    int threads;
    int64_t pts;
} H264Encoder;

static int clamp_int(int v, int lo, int hi) {
    if (v < lo) return lo;
    if (v > hi) return hi;
    return v;
}

static int encode_slot(H264Encoder *e, const YUVSlot *s, x264_nal_t **out_nals, int *out_num_nals, int *out_is_key) {
    int force_idr = s->force_idr;
    if (!e->enc || e->width != s->width || e->height != s->height) {
        if (e->enc) {
            x264_encoder_close(e->enc);
            e->enc = NULL;
        }
        x264_param_t p;
        if (x264_param_default_preset(&p, "ultrafast", "zerolatency") < 0) return -1;
        p.i_width = s->width;
        p.i_height = s->height;
        p.i_csp = X264_CSP_I420;
        p.i_fps_num = e->fps > 0 ? e->fps : 30;
        p.i_fps_den = 1;
        p.i_threads = e->threads > 0 ? e->threads : 3;
        p.b_sliced_threads = 1;
        p.i_sync_lookahead = 0;
        p.rc.i_lookahead = 0;
        p.i_bframe = 0;
        p.i_frame_reference = 1;
        p.b_deblocking_filter = 0;

        /*
         * 精确声明 BT.601 Full-Range (JFIF JPEG) + sRGB 色彩元数据：
         * MS2109 输出的 MJPEG 经 libjpeg-turbo 无损解出原始 YUV 平面为 BT.601 + Full-Range (0~255)。
         * 显式写入 VUI 后，浏览器 MSE / WebCodecs / WebRTC 均按 BT.601 Full-Range 解码，
         * 彻底消除默认按 BT.709 Limited-Range 解码导致的严重偏色、死黑与过饱和。
         */
        p.vui.b_fullrange  = 1;  /* Full range 0..255 (JFIF JPEG) */
        p.vui.i_colorprim  = 1;  /* BT.709 / sRGB primaries */
        p.vui.i_transfer   = 13; /* IEC 61966-2-1 (sRGB) */
        p.vui.i_colmatrix  = 6;  /* SMPTE 170M / BT.601 (Kr=0.299, Kb=0.114) */
        p.vui.i_chroma_loc = 1;  /* center chroma siting */

        p.analyse.b_chroma_me = 0;
        p.analyse.i_me_range = 8;
        p.analyse.b_psy = 0;

        /* 2秒短 GOP (60帧)：既减少关键帧体积占比，又彻底配合前端 MSE 历史缓冲安全回收、加速任意跳帧恢复 */
        p.i_keyint_max = p.i_fps_num * 2;
        p.i_keyint_min = 1;
        p.b_repeat_headers = 1;
        p.b_annexb = 1;
        p.b_aud = 0;
        p.i_log_level = X264_LOG_WARNING;
        p.rc.i_rc_method = X264_RC_CQP;
        p.rc.i_qp_constant = e->base_qp > 0 ? e->base_qp : 25;
        p.rc.f_ip_factor = 1.05f;
        if (x264_param_apply_profile(&p, "baseline") < 0) return -1;

        e->enc = x264_encoder_open(&p);
        if (!e->enc) return -1;
        e->width = s->width;
        e->height = s->height;
        e->cur_qp = clamp_int(e->base_qp > 0 ? e->base_qp : 25, 23, 29);
        e->pts = 0;
        force_idr = 1;
    }

    x264_picture_t pin, pout;
    x264_picture_init(&pin);
    pin.img.i_csp = X264_CSP_I420;
    pin.img.i_plane = 3;
    pin.img.plane[0] = s->y_buf;
    pin.img.i_stride[0] = s->y_stride;

    if (s->subsamp == TJSAMP_422) {
        pin.img.plane[1] = s->u_buf;
        pin.img.plane[2] = s->v_buf;
        pin.img.i_stride[1] = s->uv_stride * 2;
        pin.img.i_stride[2] = s->uv_stride * 2;
    } else if (s->subsamp == TJSAMP_420 || s->subsamp == TJSAMP_GRAY) {
        pin.img.plane[1] = s->u_buf;
        pin.img.plane[2] = s->v_buf;
        pin.img.i_stride[1] = s->uv_stride;
        pin.img.i_stride[2] = s->uv_stride;
    } else {
        pin.img.plane[1] = s->u420_buf;
        pin.img.plane[2] = s->v420_buf;
        pin.img.i_stride[1] = s->uv420_stride;
        pin.img.i_stride[2] = s->uv420_stride;
    }

    int min_qp = e->base_qp > 0 ? clamp_int(e->base_qp - 2, 22, 26) : 23;
    pin.i_pts = e->pts++;
    pin.i_type = force_idr ? X264_TYPE_IDR : X264_TYPE_AUTO;
    pin.i_qpplus1 = (force_idr ? clamp_int(e->cur_qp, min_qp, 27) : e->cur_qp) + 1;

    double t0 = monotonic_ms();
    int bytes = x264_encoder_encode(e->enc, out_nals, out_num_nals, &pin, &pout);
    double enc_ms = monotonic_ms() - t0;
    if (bytes <= 0) return bytes;

    int is_key = pout.b_keyframe ? 1 : 0;
    *out_is_key = is_key;

    /*
     * 严控单帧编码时间预算：
     * - 720p@30 (周期 33.3ms): 预算 16.5ms，静态桌面 (~7ms) 自动收敛至 QP=23 清晰显示，高动态视频自动上调至 QP 26~29 稳锁 30.0fps
     * - 1080p@15 (周期 66.7ms): 预算 34.0ms，稳锁 15.0fps 不掉帧
     */
    double budget_ms = ((long)e->width * (long)e->height >= 1500000L) ? 34.0 : 16.5;
    if (!is_key) {
        if (enc_ms > budget_ms * 1.12) {
            e->cur_qp = clamp_int(e->cur_qp + 2, min_qp, 34);
        } else if (enc_ms > budget_ms * 0.94) {
            e->cur_qp = clamp_int(e->cur_qp + 1, min_qp, 34);
        } else if (enc_ms < budget_ms * 0.65 && e->cur_qp > min_qp) {
            e->cur_qp--;
        }
    }

    return bytes;
}

/*
 * 双线程并行 JPEG 解码 + 3 槽严格保序流水线：
 * 解决复杂画面（>130KB JPEG）下单核 libjpeg-turbo 解码耗时 ~36ms 卡在 25fps 而另外两核却有 15% 空闲的问题，
 * 让 2 个解码线程交替吃满空闲核心算力，720p@30 全程稳锁 30.0 fps 不丢帧，且 1:1 严格保序归还信用。
 */
#define NUM_SLOTS 3
#define NUM_DEC_THREADS 2

typedef struct {
    YUVSlot slots[NUM_SLOTS];
    pthread_mutex_t stdin_mu;
    pthread_mutex_t mu;
    pthread_cond_t cond;
    uint64_t next_in_seq;
    uint64_t next_enc_seq;
    int active_decoders;
    int eof;
} OrderedPipeline;

static void *decoder_worker_fn(void *arg) {
    OrderedPipeline *pl = (OrderedPipeline *)arg;
    tjhandle tj = tjInitDecompress();
    size_t cap = 512 * 1024;
    uint8_t *jbuf = tj ? (uint8_t *)malloc(cap) : NULL;
    uint8_t hdr[4];

    while (tj && jbuf) {
        pthread_mutex_lock(&pl->stdin_mu);
        pthread_mutex_lock(&pl->mu);
        if (pl->eof) {
            pthread_mutex_unlock(&pl->mu);
            pthread_mutex_unlock(&pl->stdin_mu);
            break;
        }
        uint64_t my_seq = pl->next_in_seq;
        int slot_idx = (int)(my_seq % NUM_SLOTS);
        while (pl->slots[slot_idx].state != 0 && !pl->eof) {
            pthread_cond_wait(&pl->cond, &pl->mu);
        }
        if (pl->eof) {
            pthread_mutex_unlock(&pl->mu);
            pthread_mutex_unlock(&pl->stdin_mu);
            break;
        }
        pthread_mutex_unlock(&pl->mu);

        if (read_exact_fd(STDIN_FILENO, hdr, 4) != 0) {
            pthread_mutex_lock(&pl->mu);
            pl->eof = 1;
            pthread_cond_broadcast(&pl->cond);
            pthread_mutex_unlock(&pl->mu);
            pthread_mutex_unlock(&pl->stdin_mu);
            break;
        }
        uint32_t raw = ((uint32_t)hdr[0] << 24) | ((uint32_t)hdr[1] << 16) | ((uint32_t)hdr[2] << 8) | (uint32_t)hdr[3];
        int force_idr = (raw & 0x80000000U) != 0;
        uint32_t jlen = raw & 0x7fffffffU;
        if (jlen == 0 || jlen > 8 * 1024 * 1024) {
            pthread_mutex_lock(&pl->mu);
            pl->eof = 1;
            pthread_cond_broadcast(&pl->cond);
            pthread_mutex_unlock(&pl->mu);
            pthread_mutex_unlock(&pl->stdin_mu);
            break;
        }
        if (jlen > cap) {
            cap = (size_t)jlen + 65536;
            uint8_t *nb = (uint8_t *)realloc(jbuf, cap);
            if (!nb) {
                pthread_mutex_lock(&pl->mu);
                pl->eof = 1;
                pthread_cond_broadcast(&pl->cond);
                pthread_mutex_unlock(&pl->mu);
                pthread_mutex_unlock(&pl->stdin_mu);
                break;
            }
            jbuf = nb;
        }
        if (read_exact_fd(STDIN_FILENO, jbuf, jlen) != 0) {
            pthread_mutex_lock(&pl->mu);
            pl->eof = 1;
            pthread_cond_broadcast(&pl->cond);
            pthread_mutex_unlock(&pl->mu);
            pthread_mutex_unlock(&pl->stdin_mu);
            break;
        }

        pthread_mutex_lock(&pl->mu);
        pl->slots[slot_idx].state = 1; /* DECODING */
        pl->slots[slot_idx].seq = my_seq;
        pl->next_in_seq = my_seq + 1;
        pthread_mutex_unlock(&pl->mu);
        /* 立即释放 stdin_mu，让另一个解码线程并行读取并解码下一帧！ */
        pthread_mutex_unlock(&pl->stdin_mu);

        int dec_ok = (decode_into_slot(tj, jbuf, jlen, force_idr, &pl->slots[slot_idx]) == 0);

        pthread_mutex_lock(&pl->mu);
        if (!dec_ok && !pl->slots[slot_idx].valid) {
            pl->slots[slot_idx].state = 0;
            pl->eof = 1;
        } else {
            pl->slots[slot_idx].force_idr = force_idr;
            pl->slots[slot_idx].state = 2; /* READY */
        }
        pthread_cond_broadcast(&pl->cond);
        pthread_mutex_unlock(&pl->mu);
    }

    free(jbuf);
    if (tj) tjDestroy(tj);
    pthread_mutex_lock(&pl->mu);
    pl->active_decoders--;
    if (pl->active_decoders == 0) {
        pl->eof = 1;
    }
    pthread_cond_broadcast(&pl->cond);
    pthread_mutex_unlock(&pl->mu);
    return NULL;
}

int main(int argc, char **argv) {
#ifdef F_SETPIPE_SZ
    /* 扩容管道缓冲至 1MB，避免 150~300KB JPEG 写入在默认 64KB 管道上阻塞 Go 喂帧协程导致错过锁相帧点 */
    (void)fcntl(STDIN_FILENO, F_SETPIPE_SZ, 1048576);
    (void)fcntl(STDOUT_FILENO, F_SETPIPE_SZ, 524288);
#endif
    OrderedPipeline pl;
    memset(&pl, 0, sizeof(pl));
    pthread_mutex_init(&pl.stdin_mu, NULL);
    pthread_mutex_init(&pl.mu, NULL);
    pthread_cond_init(&pl.cond, NULL);

    H264Encoder enc;
    memset(&enc, 0, sizeof(enc));
    enc.fps = argc >= 2 ? atoi(argv[1]) : 30;
    enc.base_qp = argc >= 3 ? atoi(argv[2]) : 24;
    enc.threads = argc >= 4 ? atoi(argv[3]) : 3;

    pthread_t dec_th[NUM_DEC_THREADS];
    pl.active_decoders = NUM_DEC_THREADS;
    for (int i = 0; i < NUM_DEC_THREADS; i++) {
        if (pthread_create(&dec_th[i], NULL, decoder_worker_fn, &pl) != 0) {
            return 1;
        }
    }

    while (1) {
        pthread_mutex_lock(&pl.mu);
        uint64_t want_seq = pl.next_enc_seq;
        int idx = (int)(want_seq % NUM_SLOTS);
        while (!(pl.slots[idx].state == 2 && pl.slots[idx].seq == want_seq)) {
            if (pl.eof && pl.slots[idx].state != 1) {
                pthread_mutex_unlock(&pl.mu);
                goto done;
            }
            pthread_cond_wait(&pl.cond, &pl.mu);
        }
        pthread_mutex_unlock(&pl.mu);

        x264_nal_t *nals = NULL;
        int num_nals = 0, is_key = 0;
        int total_bytes = encode_slot(&enc, &pl.slots[idx], &nals, &num_nals, &is_key);

        int write_failed = 0;
        if (total_bytes > 0) {
            uint32_t ulen = (uint32_t)total_bytes;
            uint8_t out_hdr[5];
            out_hdr[0] = (uint8_t)(ulen >> 24);
            out_hdr[1] = (uint8_t)(ulen >> 16);
            out_hdr[2] = (uint8_t)(ulen >> 8);
            out_hdr[3] = (uint8_t)(ulen);
            out_hdr[4] = (uint8_t)(is_key ? 1 : 0);

            struct iovec iov[2];
            iov[0].iov_base = out_hdr;
            iov[0].iov_len = 5;
            iov[1].iov_base = nals[0].p_payload;
            iov[1].iov_len = (size_t)ulen;

            ssize_t expected = (ssize_t)(5 + (size_t)ulen);
            ssize_t written = writev(STDOUT_FILENO, iov, 2);
            if (written != expected) {
                if (written < 0 && errno != EINTR) {
                    write_failed = 1;
                } else {
                    size_t done = written > 0 ? (size_t)written : 0;
                    if (done < 5) {
                        if (write_exact_fd(STDOUT_FILENO, out_hdr + done, 5 - done) != 0) write_failed = 1;
                        done = 5;
                    }
                    if (!write_failed) {
                        size_t payload_done = done - 5;
                        if (payload_done < (size_t)ulen) {
                            if (write_exact_fd(STDOUT_FILENO, nals[0].p_payload + payload_done, (size_t)ulen - payload_done) != 0) {
                                write_failed = 1;
                            }
                        }
                    }
                }
            }
        } else {
            write_failed = 1;
        }

        pthread_mutex_lock(&pl.mu);
        pl.slots[idx].state = 0; /* FREE */
        pl.next_enc_seq = want_seq + 1;
        if (write_failed) pl.eof = 1;
        pthread_cond_broadcast(&pl.cond);
        pthread_mutex_unlock(&pl.mu);

        if (write_failed) break;
    }

done:
    pthread_mutex_lock(&pl.mu);
    pl.eof = 1;
    pthread_cond_broadcast(&pl.cond);
    pthread_mutex_unlock(&pl.mu);
    return 0;
}
