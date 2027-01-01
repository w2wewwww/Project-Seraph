#include "../runtime-gate/elf_exports.h"
#include "../src/runtime_method.h"
#include "../src/resource_version.h"
#include "../src/clone_bundle_cache.h"
#include <array>
#include <cstdio>
#include <stdexcept>

namespace {
unsigned checks = 0;
void require(bool value) { ++checks; if (!value) throw std::runtime_error("dynamic module boundary failed at check " + std::to_string(checks)); }
struct Module {
    alignas(16) std::array<unsigned char, 4096> bytes{};
    std::array<Elf64_Phdr, 3> headers{};
    dl_phdr_info info{};
    Module() {
        headers[0].p_type = PT_LOAD; headers[0].p_flags = PF_R;
        headers[0].p_memsz = headers[0].p_filesz = bytes.size();
        headers[1].p_type = PT_LOAD; headers[1].p_flags = PF_R | PF_X;
        headers[1].p_vaddr = 3072; headers[1].p_memsz = headers[1].p_filesz = 256;
        headers[2].p_type = PT_DYNAMIC; headers[2].p_vaddr = 256; headers[2].p_memsz = sizeof(Elf64_Dyn) * 6;
        info.dlpi_addr = reinterpret_cast<std::uintptr_t>(bytes.data());
        info.dlpi_phdr = headers.data(); info.dlpi_phnum = headers.size();
        const char names[] = "\0il2cpp_init\0il2cpp_shutdown\0";
        std::memcpy(bytes.data() + 1024, names, sizeof(names));
        const std::array<std::uint32_t, 5> hash{{1, 2, 1, 0, 0}};
        std::memcpy(bytes.data() + 1280, hash.data(), sizeof(hash));
        const std::array<std::pair<Elf64_Sxword, Elf64_Xword>, 5> entries{{
            {DT_SYMTAB, 512}, {DT_STRTAB, 1024}, {DT_STRSZ, sizeof(names)}, {DT_SYMENT, sizeof(Elf64_Sym)}, {DT_HASH, 1280}}};
        for (std::size_t i = 0; i < entries.size(); ++i) {
            dynamic()[i].d_tag = entries[i].first; dynamic()[i].d_un.d_val = entries[i].second;
        }
        symbol(1).st_name = 1; symbol(1).st_info = ELF64_ST_INFO(STB_GLOBAL, STT_FUNC);
        symbol(1).st_shndx = 1; symbol(1).st_value = 3072; symbol(1).st_size = 64;
    }
    Elf64_Dyn* dynamic() { return reinterpret_cast<Elf64_Dyn*>(bytes.data() + 256); }
    Elf64_Sym& symbol(std::size_t i) { return reinterpret_cast<Elf64_Sym*>(bytes.data() + 512)[i]; }
    std::uint32_t* hash() { return reinterpret_cast<std::uint32_t*>(bytes.data() + 1280); }
    std::uintptr_t resolve() { return seraph::elf_exports::View(info).function("il2cpp_init"); }
};
}
int main() {
    try {
        Module module;
        require(module.resolve() == module.info.dlpi_addr + 3072);
        module.symbol(1).st_value += 32;
        require(module.resolve() == module.info.dlpi_addr + 3104);
        module.headers[1].p_flags = PF_R; require(module.resolve() == 0); module.headers[1].p_flags = PF_R | PF_X;
        module.symbol(1).st_value = 4092; require(module.resolve() == 0); module.symbol(1).st_value = 3072;
        module.symbol(1).st_name = 200000; require(module.resolve() == 0); module.symbol(1).st_name = 1;
        module.hash()[1] = 3; module.symbol(2) = module.symbol(1); require(module.resolve() == 0); module.hash()[1] = 2;
        module.hash()[1] = 2000001; require(module.resolve() == 0); module.hash()[1] = 2;
        module.info.dlpi_phnum = 1025; require(module.resolve() == 0); module.info.dlpi_phnum = module.headers.size();
        auto saved = module.info.dlpi_phdr; module.info.dlpi_phdr = nullptr; require(module.resolve() == 0); module.info.dlpi_phdr = saved;
        require(seraph::elf_exports::View(module.info).function(nullptr) == 0);
        // Use an actual GNU hash layout, then corrupt a bucket and its terminal chain.
        module.dynamic()[4].d_tag = DT_GNU_HASH;
        const std::array<std::uint32_t, 8> gnu{{1, 1, 1, 0, 0, 0, 1, 1}};
        std::memcpy(module.hash(), gnu.data(), sizeof(gnu));
        require(module.resolve() == module.info.dlpi_addr + 3072);
        module.hash()[6] = 2000001; require(module.resolve() == 0); module.hash()[6] = 1;
        module.hash()[7] = 0; require(module.resolve() == 0);

        seraph::entry_probe::ModuleMemory memory{module.info.dlpi_addr, module.headers.data(), module.headers.size()};
        struct Method { std::uintptr_t pointer; std::uint64_t token; } method{module.info.dlpi_addr + 3072, 0x06009999};
        seraph::runtime_method::Entry entry;
        require(seraph::runtime_method::capture(memory, &method, entry));
        require(seraph::runtime_method::current(memory, entry, entry.pristine));
        method.token++; require(seraph::runtime_method::current(memory, entry, entry.pristine));
        method.pointer += 32; require(!seraph::runtime_method::current(memory, entry, entry.pristine));
        require(seraph::runtime_method::capture(memory, &method, entry));
        module.bytes[3104] = 1; require(!seraph::runtime_method::current(memory, entry, entry.pristine));
        std::array<unsigned char, 16> owned{}; owned[0] = 1;
        require(seraph::runtime_method::current(memory, entry, owned));
        method.pointer = module.info.dlpi_addr + 512; require(!seraph::runtime_method::capture(memory, &method, entry));
        method.pointer = module.info.dlpi_addr + 3324; require(!seraph::runtime_method::capture(memory, &method, entry));
        require(seraph::resource_version::selection("2027.1-beta+2", std::string(40, 'a')));
        const std::string future = std::string(seraph::bundle_cache::kBundleOrigin) + "2027.1-beta+2/Android/" + std::string(32, 'c') + ".bundle";
        require(seraph::bundle_cache::request_version(future) == std::string(32, 'c'));
        require(seraph::bundle_cache::request_resource_version(future) == "2027.1-beta+2");
        const seraph::bundle_cache::Entry supplement{ "cccccccccccccccccccccccccccccccc", "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", 16, nullptr, seraph::bundle_cache::Storage::Supplemental };
        require(seraph::bundle_cache::relative_path(supplement, "2027.1-beta+2").find("/2027.1-beta+2/") != std::string::npos);
        require(seraph::bundle_cache::request_resource_version(std::string(seraph::bundle_cache::kBundleOrigin) + "../Android/" + std::string(32, 'c') + ".bundle").empty());
        for (const auto* invalid : {"", "../client", "v/client", ".client", "client..old"}) require(!seraph::resource_version::valid(invalid));
        std::printf("{\"passed\":true,\"checks\":%u,\"scope\":\"dynamic exports, MethodInfo entries, owned prefixes and independent resource labels\"}\n", checks);
        return 0;
    } catch (const std::exception& error) { std::fprintf(stderr, "%s\n", error.what()); return 1; }
}
