// Reference driver for tools/ps2float.py.
//
// Links PCSX2's PS2Float.cpp unmodified (copied into a scratch build dir by
// build.sh, with stub headers from ./stubs) and also evaluates the stock
// recompiler models on real SSE hardware with the MXCSR settings PCSX2 uses.
//
// Input (stdin), one case per line, hex operands:
//     <op> <a> [<b> [<c> [<accof>]]]
// Output (stdout), one line per case:
//     <result:08x> <dz><iv><of><uf>
//
// PS2Float ops (pcsx2/PS2Float.cpp, called the way FPU.cpp / VUops.cpp do):
//   add sub mul div            a op b
//   sqrt                       sqrt(a)
//   rsqrt                      a / sqrt(b)            PS2Float(a).Rsqrt(b)
//   madd msub                  acc=a, b*c             PS2Float(a).MulAdd(b, c)
//   madda msuba                acc=a, b*c, acc.of=d   PS2Float(a).MulAddAcc(b, c)
//   fpudiv                     FPU.cpp DIV_S: checkDivideByZero() then Div
// SSE models (flags always 0000):
//   cadd csub cmul cdiv csqrt  IEEE chop, DAZ+FTZ, fpuFloat clamp (plain SSE)
//   ndiv nsqrt                 same with round-to-nearest
//   eadd esub emul ediv esqrt  x86/iFPU.cpp EE FPU recompiler, default config
//   emadd emsub                acc=a, b*c

#include <cstdio>
#include <cstring>
#include <cstdint>
#include <bit>
#include <string>
#include <xmmintrin.h>

#include "common/Pcsx2Defs.h"
#include "PS2Float.h"

// MXCSR: all exceptions masked (0x1F80), DAZ (0x0040), FTZ (0x8000), RC bits 13-14.
static constexpr u32 CSR_CHOP = 0x1F80 | 0x0040 | 0x8000 | 0x6000;
static constexpr u32 CSR_NEAREST = 0x1F80 | 0x0040 | 0x8000;

static constexpr u32 FMAX = 0x7F7FFFFF;
static constexpr u32 FMIN = 0xFF7FFFFF;

static inline void set_csr(u32 csr)
{
	volatile u32 v = csr;
	asm volatile("ldmxcsr %0" ::"m"(v) : "memory");
}

static inline __m128 ld(u32 x) { return _mm_set_ss(std::bit_cast<float>(x)); }
static inline u32 st(__m128 v) { return std::bit_cast<u32>(_mm_cvtss_f32(v)); }

enum SseOp { OP_ADD, OP_SUB, OP_MUL, OP_DIV, OP_SQRT, OP_CLAMP, OP_MINMAX };

// One SSE scalar op under the given MXCSR. Inputs/outputs go through volatile
// memory so the compiler cannot move the arithmetic across the ldmxcsr.
static u32 sse(SseOp op, u32 a, u32 b, u32 csr)
{
	set_csr(csr);
	volatile u32 va = a, vb = b;
	__m128 x = ld(va), y = ld(vb), r;
	switch (op)
	{
		case OP_ADD: r = _mm_add_ss(x, y); break;
		case OP_SUB: r = _mm_sub_ss(x, y); break;
		case OP_MUL: r = _mm_mul_ss(x, y); break;
		case OP_DIV: r = _mm_div_ss(x, y); break;
		case OP_SQRT: r = _mm_sqrt_ss(x); break;
		// iFPU.cpp fpuFloat(): MINSS with +fMax, then MAXSS with -fMax
		case OP_CLAMP: r = _mm_max_ss(_mm_min_ss(x, ld(FMAX)), ld(FMIN)); break;
		// iFPU.cpp recSQRT_S_xmm: positive-only clamp before sqrt
		case OP_MINMAX: r = _mm_min_ss(x, ld(FMAX)); break;
		default: r = x; break;
	}
	volatile u32 out = st(r);
	set_csr(CSR_CHOP);
	return out;
}

static u32 clamp(u32 x) { return sse(OP_CLAMP, x, 0, CSR_CHOP); }

// x86/iFPU.cpp FPU_ADD_SUB(): mask the smaller operand down to one guard bit,
// then a plain SSE add/sub under the FPU MXCSR (chop).
static u32 ee_addsub(u32 d, u32 t, bool issub)
{
	int diff = (int)((d >> 23) & 0xff) - (int)((t >> 23) & 0xff);
	if (diff >= 25)
		t &= 0x80000000u;
	else if (diff > 0)
		t &= 0xffffffffu << (diff - 1);
	else if (diff == 0)
		;
	else if (diff > -25)
		d &= 0xffffffffu << (-diff - 1);
	else
		d &= 0x80000000u;
	return sse(issub ? OP_SUB : OP_ADD, d, t, CSR_CHOP);
}

static u32 ee_div(u32 a, u32 b)
{
	// recDIVhelper1: CMPEQSS against 0.0 (DAZ makes denormals compare equal)
	if ((b & 0x7F800000) == 0)
		return ((a ^ b) & 0x80000000u) | FMAX;
	// FPUDivFPCR defaults to round-to-nearest
	return clamp(sse(OP_DIV, a, b, CSR_NEAREST));
}

static u32 ee_sqrt(u32 a)
{
	u32 x = sse(OP_MINMAX, a & 0x7fffffffu, 0, CSR_CHOP);
	return sse(OP_SQRT, x, 0, CSR_NEAREST);
}

static u32 fpu_div(u32 a, u32 b, PS2Float& out)
{
	// FPU.cpp DIV_S: checkDivideByZero() runs before the soft-float path
	if ((b & 0x7F800000) == 0)
	{
		out = PS2Float(((b ^ a) & 0x80000000u) | FMAX);
		if ((a & 0x7F800000) == 0)
			out.iv = true;
		else
			out.dz = true;
		return out.raw;
	}
	out = PS2Float(a).Div(PS2Float(b));
	return out.raw;
}

int main()
{
	char line[256];
	char op[32];
	set_csr(CSR_CHOP);
	while (std::fgets(line, sizeof(line), stdin))
	{
		unsigned a = 0, b = 0, c = 0, d = 0;
		int n = std::sscanf(line, "%31s %x %x %x %x", op, &a, &b, &c, &d);
		if (n < 2)
			continue;
		PS2Float r(0u);
		bool soft = true;
		u32 sres = 0;
		std::string o(op);

		if (o == "add") r = PS2Float(a).Add(PS2Float(b));
		else if (o == "sub") r = PS2Float(a).Sub(PS2Float(b));
		else if (o == "mul") r = PS2Float(a).Mul(PS2Float(b));
		else if (o == "div") r = PS2Float(a).Div(PS2Float(b));
		else if (o == "sqrt") r = PS2Float(a).Sqrt();
		else if (o == "rsqrt") r = PS2Float(a).Rsqrt(PS2Float(b));
		else if (o == "madd") r = PS2Float(a).MulAdd(PS2Float(b), PS2Float(c));
		else if (o == "msub") r = PS2Float(a).MulSub(PS2Float(b), PS2Float(c));
		else if (o == "madda" || o == "msuba")
		{
			// VUops.cpp vuAccurateMulAddAcc: acc carries its overflow state
			PS2Float acc = PS2Float(a);
			acc.of = d != 0;
			r = (o == "madda") ? acc.MulAddAcc(PS2Float(b), PS2Float(c))
			                   : acc.MulSubAcc(PS2Float(b), PS2Float(c));
		}
		else if (o == "fpudiv") fpu_div(a, b, r);
		else
		{
			soft = false;
			if (o == "cadd") sres = clamp(sse(OP_ADD, a, b, CSR_CHOP));
			else if (o == "csub") sres = clamp(sse(OP_SUB, a, b, CSR_CHOP));
			else if (o == "cmul") sres = clamp(sse(OP_MUL, a, b, CSR_CHOP));
			else if (o == "cdiv") sres = clamp(sse(OP_DIV, a, b, CSR_CHOP));
			else if (o == "ndiv") sres = clamp(sse(OP_DIV, a, b, CSR_NEAREST));
			else if (o == "csqrt") sres = sse(OP_SQRT, sse(OP_MINMAX, a & 0x7fffffffu, 0, CSR_CHOP), 0, CSR_CHOP);
			else if (o == "nsqrt") sres = sse(OP_SQRT, sse(OP_MINMAX, a & 0x7fffffffu, 0, CSR_CHOP), 0, CSR_NEAREST);
			else if (o == "eadd") sres = clamp(ee_addsub(a, b, false));
			else if (o == "esub") sres = clamp(ee_addsub(a, b, true));
			else if (o == "emul") sres = clamp(sse(OP_MUL, a, b, CSR_CHOP));
			else if (o == "ediv") sres = ee_div(a, b);
			else if (o == "esqrt") sres = ee_sqrt(a);
			else if (o == "emadd") sres = clamp(ee_addsub(sse(OP_MUL, b, c, CSR_CHOP), a, false));
			else if (o == "emsub") sres = clamp(ee_addsub(a, sse(OP_MUL, b, c, CSR_CHOP), true));
			else
			{
				std::fprintf(stderr, "unknown op %s\n", op);
				return 2;
			}
		}

		if (soft)
			std::printf("%08x %d%d%d%d\n", r.raw, r.dz, r.iv, r.of, r.uf);
		else
			std::printf("%08x 0000\n", sres);
	}
	return 0;
}
