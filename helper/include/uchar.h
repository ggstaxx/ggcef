// Zig's bundled macOS headers have no <uchar.h>. CEF needs only the types C11 defines there.
#pragma once
#include <stdint.h>
typedef uint_least16_t char16_t;
typedef uint_least32_t char32_t;
