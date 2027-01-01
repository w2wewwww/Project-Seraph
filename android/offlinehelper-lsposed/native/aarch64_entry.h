#pragma once
#include <array>
#include <cstdint>
#include <stdexcept>

namespace helper {
inline std::uintptr_t arm64_offset(std::uintptr_t address, std::int64_t offset) {
    if (offset < 0) {
        const auto distance = static_cast<std::uint64_t>(-(offset + 1)) + 1;
        if (distance > address) throw std::runtime_error("ARM64 跳转地址下溢");
        return address - static_cast<std::uintptr_t>(distance);
    }
    const auto distance = static_cast<std::uint64_t>(offset);
    if (distance > UINTPTR_MAX - address) throw std::runtime_error("ARM64 跳转地址上溢");
    return address + static_cast<std::uintptr_t>(distance);
}

// Only pure branch veneers are followed. BL, register setup and function
// prologues remain part of the callable function. Every instruction and literal
// is read through the caller's verified current mapping reader.
template<class Reader, class Owner>
std::uintptr_t arm64_callable(std::uintptr_t entry, Reader read, Owner owner) {
    std::array<std::uintptr_t, 16> visited{};
    for (std::size_t depth = 0; depth < visited.size(); ++depth) {
        if (!entry || (entry & 3)) throw std::runtime_error("ARM64 初始化入口未按指令对齐");
        for (std::size_t prior = 0; prior < depth; ++prior)
            if (visited[prior] == entry) throw std::runtime_error("ARM64 初始化跳转形成循环");
        visited[depth] = entry;
        std::uintptr_t cursor = entry;
        std::uint32_t instruction = 0;
        if (!read(cursor, &instruction, sizeof(instruction))) throw std::runtime_error("ARM64 初始化指令不在可读执行映射内");
        for (int padding = 0; padding < 2 &&
                (instruction == 0xd503201f || (instruction & 0xffffff3f) == 0xd503241f); ++padding) {
            cursor = arm64_offset(cursor, 4);
            if (!read(cursor, &instruction, sizeof(instruction))) throw std::runtime_error("ARM64 初始化填充超出可读执行映射");
        }
        if ((instruction & 0xfc000000) == 0x14000000) {
            std::int64_t displacement = instruction & 0x03ffffff;
            if (displacement & 0x02000000) displacement -= 0x04000000;
            entry = arm64_offset(cursor, displacement * 4);
            continue;
        }
        if ((instruction & 0xff000000) == 0x58000000) {
            const unsigned reg = instruction & 31;
            std::uint32_t branch = 0;
            if ((reg == 16 || reg == 17) && read(arm64_offset(cursor, 4), &branch, sizeof(branch)) &&
                    (branch & 0xfffffc1f) == 0xd61f0000 && ((branch >> 5) & 31) == reg) {
                std::int64_t displacement = (instruction >> 5) & 0x7ffff;
                if (displacement & 0x40000) displacement -= 0x80000;
                std::uint64_t target = 0;
                if (!read(arm64_offset(cursor, displacement * 4), &target, sizeof(target)))
                    throw std::runtime_error("ARM64 初始化跳转字面量不在可读执行映射内");
                if (target > UINTPTR_MAX) throw std::runtime_error("ARM64 初始化跳转字面量溢出");
                entry = static_cast<std::uintptr_t>(target);
                continue;
            }
        }
        if (!owner(entry)) throw std::runtime_error("初始化代理不属于当前 IL2CPP 或 Seraph 引导模块");
        return entry;
    }
    throw std::runtime_error("ARM64 初始化跳转层数超出边界");
}
} // namespace helper
