#pragma once
#include <elf.h>
#include <link.h>
#include <cstdint>
#include <cstring>
#include <limits>

namespace seraph::elf_exports {
// Bounded in-memory export lookup for linker callbacks. No loader calls, VM
// calls, section-table assumptions or release-specific addresses are used.
class View {
public:
    explicit View(const dl_phdr_info& info) : info_(info), base_(info.dlpi_addr) {}
    bool mapped(std::uintptr_t address, std::size_t bytes, unsigned flags = PF_R) const noexcept {
        if (bytes == 0 || address > std::numeric_limits<std::uintptr_t>::max() - bytes ||
            info_.dlpi_phdr == nullptr || info_.dlpi_phnum == 0 || info_.dlpi_phnum > 1024) return false;
        for (std::size_t i = 0; i < info_.dlpi_phnum; ++i) {
            const auto& p = info_.dlpi_phdr[i];
            if (p.p_type != PT_LOAD || (p.p_flags & flags) != flags || p.p_vaddr > UINTPTR_MAX - base_) continue;
            const auto start = base_ + p.p_vaddr;
            if (p.p_memsz <= UINTPTR_MAX - start && address >= start && address + bytes <= start + p.p_memsz) return true;
        }
        return false;
    }
    std::uintptr_t function(const char* name) const noexcept {
        if (name == nullptr || info_.dlpi_phdr == nullptr || info_.dlpi_phnum == 0 || info_.dlpi_phnum > 1024) return 0;
        const Elf64_Dyn* dynamic = nullptr; std::size_t count = 0;
        for (std::size_t i = 0; i < info_.dlpi_phnum; ++i) {
            const auto& p = info_.dlpi_phdr[i];
            if (p.p_type != PT_DYNAMIC) continue;
            if (dynamic != nullptr || p.p_vaddr > UINTPTR_MAX - base_ || p.p_memsz < sizeof(Elf64_Dyn) || p.p_memsz > 65536) return 0;
            const auto address = base_ + p.p_vaddr;
            if (!mapped(address, p.p_memsz)) return 0;
            dynamic = reinterpret_cast<const Elf64_Dyn*>(address); count = p.p_memsz / sizeof(Elf64_Dyn);
        }
        if (dynamic == nullptr) return 0;
        std::uintptr_t symbols = 0, strings = 0, hash = 0, gnu = 0; std::size_t strings_size = 0; bool end = false;
        for (std::size_t i = 0; i < count; ++i) {
            const auto& d = dynamic[i]; if (d.d_tag == DT_NULL) { end = true; break; }
            if (d.d_tag == DT_SYMENT && d.d_un.d_val != sizeof(Elf64_Sym)) return 0;
            if (d.d_tag == DT_STRSZ) strings_size = d.d_un.d_val;
            if (d.d_tag == DT_SYMTAB) symbols = pointer(d.d_un.d_ptr);
            if (d.d_tag == DT_STRTAB) strings = pointer(d.d_un.d_ptr);
            if (d.d_tag == DT_HASH) hash = pointer(d.d_un.d_ptr);
            if (d.d_tag == DT_GNU_HASH) gnu = pointer(d.d_un.d_ptr);
        }
        if (!end || symbols == 0 || strings == 0 || strings_size == 0 || strings_size > 64 * 1024 * 1024 || !mapped(strings, strings_size)) return 0;
        std::size_t symbols_count = 0;
        if (hash != 0 && mapped(hash, 8)) {
            std::uint32_t header[2]; std::memcpy(header, reinterpret_cast<const void*>(hash), sizeof(header));
            if (header[0] == 0 || header[0] > 2000000 || header[1] > 2000000 ||
                !mapped(hash, 8ULL + 4ULL * header[0] + 4ULL * header[1])) return 0;
            symbols_count = header[1];
        } else if (gnu != 0) symbols_count = gnu_count(gnu);
        if (symbols_count == 0 || symbols_count > 2000000 || !mapped(symbols, symbols_count * sizeof(Elf64_Sym))) return 0;
        const auto wanted = std::strlen(name); if (wanted == 0 || wanted > 128) return 0;
        std::uintptr_t found = 0;
        for (std::size_t i = 0; i < symbols_count; ++i) {
            Elf64_Sym s; std::memcpy(&s, reinterpret_cast<const void*>(symbols + i * sizeof(s)), sizeof(s));
            if (s.st_shndx == SHN_UNDEF || ELF64_ST_TYPE(s.st_info) != STT_FUNC ||
                (ELF64_ST_BIND(s.st_info) != STB_GLOBAL && ELF64_ST_BIND(s.st_info) != STB_WEAK) ||
                s.st_name >= strings_size || wanted + 1 > strings_size - s.st_name) continue;
            if (std::memcmp(reinterpret_cast<const void*>(strings + s.st_name), name, wanted + 1) != 0) continue;
            if (s.st_value > UINTPTR_MAX - base_) return 0;
            const auto target = base_ + s.st_value;
            if (target % 4 != 0 || !mapped(target, 16, PF_R | PF_X) || found != 0) return 0;
            found = target;
        }
        return found;
    }
private:
    const dl_phdr_info& info_; std::uintptr_t base_;
    std::uintptr_t pointer(std::uintptr_t value) const noexcept {
        if (mapped(value, 1)) return value;
        return value <= UINTPTR_MAX - base_ && mapped(base_ + value, 1) ? base_ + value : 0;
    }
    std::size_t gnu_count(std::uintptr_t hash) const noexcept {
        if (!mapped(hash, 16)) return 0;
        std::uint32_t header[4]; std::memcpy(header, reinterpret_cast<const void*>(hash), sizeof(header));
        const auto buckets = header[0], first = header[1], bloom = header[2];
        if (buckets == 0 || buckets > 2000000 || bloom == 0 || bloom > 2000000 || first > 2000000) return 0;
        const auto offset = 16ULL + 8ULL * bloom;
        if (offset > UINTPTR_MAX - hash || !mapped(hash, offset + 4ULL * buckets)) return 0;
        const auto bucket_address = hash + offset, chains = bucket_address + 4ULL * buckets;
        std::uint32_t maximum = 0;
        for (std::size_t i = 0; i < buckets; ++i) {
            std::uint32_t value; std::memcpy(&value, reinterpret_cast<const void*>(bucket_address + 4 * i), 4);
            if (value != 0 && (value < first || value >= 2000000)) return 0;
            if (value > maximum) maximum = value;
        }
        if (maximum == 0) return first;
        if (maximum < first || maximum >= 2000000) return 0;
        for (std::size_t index = maximum; index < 2000000; ++index) {
            const auto offset_chain = 4ULL * (index - first);
            if (offset_chain > UINTPTR_MAX - chains || !mapped(chains + offset_chain, 4)) return 0;
            std::uint32_t value; std::memcpy(&value, reinterpret_cast<const void*>(chains + offset_chain), 4);
            if (value & 1u) return index + 1;
        }
        return 0;
    }
};
}
