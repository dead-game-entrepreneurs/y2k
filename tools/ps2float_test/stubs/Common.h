// Minimal stand-in for pcsx2/Common.h: PS2Float.cpp only needs Console.Error.
#pragma once
#include <cstdio>

struct ConsoleStub
{
	void Error(const char* msg) const { std::fprintf(stderr, "Console.Error: %s\n", msg); }
};
static ConsoleStub Console;
