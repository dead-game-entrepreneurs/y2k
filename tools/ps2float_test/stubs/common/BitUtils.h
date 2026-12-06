// Minimal stand-in for pcsx2 common/BitUtils.h. The three helpers PS2Float.cpp
// uses are copied verbatim from the real header (Common namespace).
#pragma once
#include "common/Pcsx2Defs.h"
#include <bit>

static inline int _BitScanReverse(unsigned long* const Index, const unsigned long Mask)
{
	if (Mask == 0)
		return 0;
	*Index = 31 - __builtin_clz(Mask);
	return 1;
}

namespace Common
{
	static constexpr s32 normalizeAmounts[] = {
		0, 0, 0, 0, 0, 0, 0, 0, 0, 8, 8, 8, 8, 8, 8, 8, 8, 16, 16, 16, 16, 16, 16, 16, 16, 24, 24, 24, 24, 24, 24, 24};

	__fi static s32 BitScanReverse(u32 b)
	{
		if (b == 0)
			return -1;
		unsigned long index;
		::_BitScanReverse(&index, b);
		return static_cast<s32>(index);
	}

	__fi static u32 CountLeadingSignBits(s32 n)
	{
		if (n < 0)
			n = ~n;
		if (n == 0)
			return 32;
		return std::countl_zero(static_cast<u32>(n));
	}
} // namespace Common
