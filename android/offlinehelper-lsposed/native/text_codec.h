#pragma once
#include <cstddef>
#include <string>

namespace helper {
// Keep managed UTF-16 intact across JNI's modified-UTF-8 boundary by publishing
// names as JSON escapes. JSON readers reconstruct both BMP text and surrogate pairs.
inline std::string json_utf16(const char16_t* text, std::size_t length) {
    if (!text || !length || length > 512) return {};
    const char* digits = "0123456789abcdef";
    std::string result = "\"";
    for (std::size_t index = 0; index < length; ++index) {
        unsigned value = text[index];
        if (value >= 0xd800 && value <= 0xdbff) {
            if (index + 1 >= length || text[index + 1] < 0xdc00 || text[index + 1] > 0xdfff) value = 0xfffd;
        } else if (value >= 0xdc00 && value <= 0xdfff && (index == 0 || text[index - 1] < 0xd800 || text[index - 1] > 0xdbff)) value = 0xfffd;
        if (value == '"' || value == '\\') { result += '\\'; result += static_cast<char>(value); }
        else if (value >= 0x20 && value <= 0x7e) result += static_cast<char>(value);
        else {
            result += "\\u";
            for (int shift = 12; shift >= 0; shift -= 4) result += digits[(value >> shift) & 15];
        }
    }
    return result + '"';
}
} // namespace helper
