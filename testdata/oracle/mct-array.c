/* Writes a codestream with an array-based multiple component transform (ISO/IEC
 * 15444-2: MCT, MCC, MCO and CBD) through OpenJPEG's own opj_set_MCT, which
 * opj_compress -m cannot reach in the installed build. The source is the
 * expected decode: three planes R = x*4, G = y*4, B = (x+y)*2, 64x64.
 *
 *   cc mkmct.c -I.../openjpeg-2.5 -L... -lopenjp2 -o mkmct && ./mkmct out.j2k out.raw
 */
#include <openjpeg.h>
#include <stdio.h>
#include <string.h>

static void say(const char *m, void *d) { (void)d; fprintf(stderr, "openjpeg: %s", m); }

int main(int argc, char **argv)
{
	enum { W = 64, H = 64 };
	opj_cparameters_t p;
	opj_image_cmptparm_t c[3];
	/* The forward array: a rotation of the components, 0 1 0 / 0 0 1 / 1 0 0. */
	OPJ_FLOAT32 m[9] = {0, 1, 0, 0, 0, 1, 1, 0, 0};
	OPJ_INT32 dc[3] = {128, 128, 128};
	int i, k;
	if (argc != 3) return 2;
	opj_set_default_encoder_parameters(&p);
	p.irreversible = 1;
	p.tcp_numlayers = 1;
	p.tcp_rates[0] = 0;
	p.cp_disto_alloc = 1;
	memset(c, 0, sizeof c);
	for (k = 0; k < 3; k++) {
		c[k].dx = c[k].dy = 1; c[k].w = W; c[k].h = H; c[k].prec = 8;
	}
	opj_image_t *img = opj_image_create(3, c, OPJ_CLRSPC_SRGB);
	img->x1 = W; img->y1 = H;
	FILE *raw = fopen(argv[2], "wb");
	for (k = 0; k < 3; k++)
		for (i = 0; i < W * H; i++) {
			int x = i % W, y = i / W, v = k == 0 ? 4 * x : k == 1 ? 4 * y : 2 * (x + y);
			img->comps[k].data[i] = v;
			fputc(v, raw);
		}
	fclose(raw);
	if (!opj_set_MCT(&p, m, dc, 3)) return 3;
	opj_codec_t *codec = opj_create_compress(OPJ_CODEC_J2K);
	opj_set_error_handler(codec, say, 0);
	opj_set_warning_handler(codec, say, 0);
	opj_stream_t *s = opj_stream_create_default_file_stream(argv[1], OPJ_FALSE);
	int ok = opj_setup_encoder(codec, &p, img) && opj_start_compress(codec, img, s) &&
	         opj_encode(codec, s) && opj_end_compress(codec, s);
	opj_stream_destroy(s);
	opj_destroy_codec(codec);
	opj_image_destroy(img);
	printf("rsiz 0x%04x, %s\n", p.rsiz, ok ? "written" : "failed");
	return !ok;
}
