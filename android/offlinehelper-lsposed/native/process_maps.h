#pragma once
#include <charconv>
#include <cstdint>
#include <cstring>
#include <istream>
#include <sstream>
#include <stdexcept>
#include <string>
#include <vector>

namespace helper {
// /proc/self/maps describes the actual page mappings, including executable
// ELF alignment gaps used by the client's branch islands.
class ProcessMaps {
    struct Mapping { std::uintptr_t begin, end; bool readable, executable; };
    std::vector<Mapping> mappings_;
    static std::uintptr_t address(const std::string& value) {
        std::uintptr_t result = 0;
        const auto parsed = std::from_chars(value.data(), value.data() + value.size(), result, 16);
        if (value.empty() || parsed.ec != std::errc{} || parsed.ptr != value.data() + value.size())
            throw std::runtime_error("当前进程映射地址无效");
        return result;
    }
public:
    explicit ProcessMaps(std::istream& stream) {
        std::string line;
        while (std::getline(stream, line)) {
            std::istringstream fields(line); std::string span, flags;
            if (!(fields >> span >> flags)) throw std::runtime_error("当前进程映射行不完整");
            const auto dash = span.find('-');
            if (dash == std::string::npos || flags.size() != 4 ||
                    (flags[0] != 'r' && flags[0] != '-') || (flags[1] != 'w' && flags[1] != '-') ||
                    (flags[2] != 'x' && flags[2] != '-') || (flags[3] != 'p' && flags[3] != 's'))
                throw std::runtime_error("当前进程映射范围或权限无效");
            const auto begin = address(span.substr(0, dash)), end = address(span.substr(dash + 1));
            if (begin >= end || (!mappings_.empty() && begin < mappings_.back().end) || mappings_.size() >= 65536)
                throw std::runtime_error("当前进程映射重叠或超出边界");
            mappings_.push_back({begin, end, flags[0] == 'r', flags[2] == 'x'});
        }
        if (!stream.eof() || mappings_.empty()) throw std::runtime_error("无法读取当前进程映射");
    }
    bool contains(std::uintptr_t start, std::size_t size, bool executable = true) const {
        if (!size || size > UINTPTR_MAX - start) return false;
        for (const auto& mapping : mappings_) {
            if (mapping.begin > start) break;
            if (mapping.readable && (!executable || mapping.executable) &&
                    start >= mapping.begin && start + size <= mapping.end) return true;
        }
        return false;
    }
    bool read(std::uintptr_t start, void* output, std::size_t size, bool executable = true) const {
        if (!output || !contains(start, size, executable)) return false;
        std::memcpy(output, reinterpret_cast<const void*>(start), size);
        return true;
    }
};
} // namespace helper
