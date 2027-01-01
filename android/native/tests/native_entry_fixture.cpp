// Standalone synthetic memory/declaration boundaries. No game or VM is loaded.
// Including the implementation avoids adding test bypass exports to production.
#include "../src/native_entries.cpp"

#include <cstdio>
#include <functional>
#include <stdexcept>

namespace {
using namespace seraph::entry_probe;

void require(bool condition, const char* reason) {
    if (!condition) throw std::runtime_error(reason);
}

struct Fixture {
    alignas(16) std::array<unsigned char, 0x8000> bytes{};
    std::array<ElfW(Phdr), 2> programs{};
    ModuleMemory memory;
    ModuleProfile module{"Fixture.dll", 0x100, 0x200, 0x300, 2};
    MethodProfile method{0, "Fixture", "Class", nullptr, "Read", "Fixture/Class.Read",
        0x06000001, 1, 0x86, 0, 0x5000, {}, false};

    Fixture() : memory{reinterpret_cast<std::uintptr_t>(bytes.data()), programs.data(), programs.size(), 0} {
        programs[0].p_type = PT_LOAD;
        programs[0].p_flags = PF_R;
        programs[0].p_filesz = programs[0].p_memsz = 0x4000;
        programs[1].p_type = PT_LOAD;
        programs[1].p_flags = PF_R | PF_X;
        programs[1].p_vaddr = 0x4000;
        programs[1].p_filesz = programs[1].p_memsz = 0x4000;
        write64(0x100, memory.base + module.name_rva);
        write64(0x108, 2);
        write64(0x110, memory.base + module.array_rva);
        std::memcpy(bytes.data() + module.name_rva, module.assembly, std::strlen(module.assembly) + 1);
        write64(module.array_rva, memory.base + method.entry_rva);
        for (std::size_t i = 0; i < method.entry_bytes.size(); ++i) {
            method.entry_bytes[i] = static_cast<unsigned char>(i + 1);
            bytes[method.entry_rva + i] = method.entry_bytes[i];
        }
    }

    void write64(std::uintptr_t rva, std::uint64_t value) { std::memcpy(bytes.data() + rva, &value, 8); }
    MethodDeclaration declaration() const { return {method.token, method.parameters, method.flags,
        method.implementation_flags, false, false, true}; }
};

int cases = 0;
void run(const char* name, const std::function<void()>& body) {
    body();
    ++cases;
    std::printf("PASS %s\n", name);
}
} // namespace

int main() {
    try {
        run("false_vm_lease_returns_before_read_or_bind", [] {
            const auto result = seraph::diagnose_native_entries(reinterpret_cast<void*>(1),
                reinterpret_cast<void*>(1), "unverified", false, 191, nullptr);
            require(result.phase == "deferred" && result.exports_bound == 0 && result.slots_verified == 0,
                "unleased native probe attempted work");
        });
        run("wrong_fingerprint_is_rejected_before_bind", [] {
            const auto result = seraph::diagnose_native_entries(reinterpret_cast<void*>(1),
                reinterpret_cast<void*>(1), "unverified", true, 191, nullptr);
            require(result.phase == "failed" && result.exports_bound == 0, "wrong fingerprint bound VM APIs");
        });
        run("valid_fixed_module_prefix", [] {
            Fixture f; require(verify_module(f.memory, f.module).verified, "valid module rejected");
        });
        run("untrusted_name_pointer_is_never_dereferenced", [] {
            Fixture f; f.write64(0x100, 1);
            require(!verify_module(f.memory, f.module).verified && f.memory.bounded_reads == 1,
                "unknown name pointer was followed");
        });
        run("wrong_module_count", [] {
            Fixture f; f.write64(0x108, 3);
            require(!verify_module(f.memory, f.module).verified, "wrong module count accepted");
        });
        run("nonzero_count_padding", [] {
            Fixture f; f.write64(0x108, (std::uint64_t{1} << 32) | 2);
            require(!verify_module(f.memory, f.module).verified, "nonzero count padding accepted");
        });
        run("untrusted_array_pointer_is_never_dereferenced", [] {
            Fixture f; f.write64(0x110, 1);
            require(!verify_module(f.memory, f.module).verified && f.memory.bounded_reads == 1,
                "unknown array pointer was followed");
        });
        run("different_exact_module_name", [] {
            Fixture f; f.bytes[f.module.name_rva] ^= 1;
            require(!verify_module(f.memory, f.module).verified, "different module name accepted");
        });
        run("prefix_outside_module_is_not_read", [] {
            Fixture f; f.module.module_rva = 0x9000;
            require(!verify_module(f.memory, f.module).verified && f.memory.bounded_reads == 0,
                "outside prefix was read");
        });
        run("array_not_file_backed", [] {
            Fixture f; f.module.array_rva = 0x8000; f.write64(0x110, f.memory.base + f.module.array_rva);
            require(!verify_module(f.memory, f.module).verified, "outside method array accepted");
        });
        run("valid_declaration_owner_token_and_flags", [] {
            Fixture f; require(matches_declaration(f.method, f.declaration()), "valid declaration rejected");
        });
        run("inherited_declaration_owner_rejected", [] {
            Fixture f; auto d = f.declaration(); d.declared_on_selected_class = false;
            require(!matches_declaration(f.method, d), "inherited declaration accepted");
        });
        run("different_runtime_token_rejected", [] {
            Fixture f; auto d = f.declaration(); ++d.token;
            require(!matches_declaration(f.method, d), "different runtime token accepted");
        });
        run("different_runtime_flags_rejected", [] {
            Fixture f; auto d = f.declaration(); d.flags ^= 0x10;
            require(!matches_declaration(f.method, d), "different runtime flags accepted");
        });
        run("different_implementation_flags_rejected", [] {
            Fixture f; auto d = f.declaration(); d.implementation_flags = 1;
            require(!matches_declaration(f.method, d), "different implementation flags accepted");
        });
        run("different_parameter_count_rejected", [] {
            Fixture f; auto d = f.declaration(); ++d.parameters;
            require(!matches_declaration(f.method, d), "different parameter count accepted");
        });
        run("generic_definition_rejected", [] {
            Fixture f; auto d = f.declaration(); d.generic = true;
            require(!matches_declaration(f.method, d), "generic definition accepted");
        });
        run("inflated_method_rejected", [] {
            Fixture f; auto d = f.declaration(); d.inflated = true;
            require(!matches_declaration(f.method, d), "inflated method accepted");
        });
        run("valid_live_slot_and_code_prefix", [] {
            Fixture f; const auto result = verify_slot_and_code(f.memory, f.module, f.method);
            require(result.verified && !result.expected_null && f.memory.bounded_reads == 2,
                "valid live slot/code rejected");
        });
        run("untrusted_slot_pointer_is_never_dereferenced", [] {
            Fixture f; f.write64(f.module.array_rva, 1);
            require(!verify_slot_and_code(f.memory, f.module, f.method).verified && f.memory.bounded_reads == 1,
                "unknown code pointer was followed");
        });
        run("changed_live_code_prefix", [] {
            Fixture f; f.bytes[f.method.entry_rva] ^= 1;
            require(!verify_slot_and_code(f.memory, f.module, f.method).verified, "changed code accepted");
        });
        run("nonexecutable_code_segment", [] {
            Fixture f; f.programs[1].p_flags = PF_R;
            require(!verify_slot_and_code(f.memory, f.module, f.method).verified && f.memory.bounded_reads == 1,
                "nonexecutable code was read");
        });
        run("short_entry_prefix_outside_segment", [] {
            Fixture f; f.method.entry_rva = 0x7ff8; f.write64(f.module.array_rva, f.memory.base + f.method.entry_rva);
            require(!verify_slot_and_code(f.memory, f.module, f.method).verified && f.memory.bounded_reads == 1,
                "entry prefix crossed its segment");
        });
        run("abstract_null_slot_is_recorded", [] {
            Fixture f; f.method.token = 0x06000002; f.method.flags |= 0x400; f.method.entry_rva = 0;
            const auto result = verify_slot_and_code(f.memory, f.module, f.method);
            require(result.verified && result.expected_null && f.memory.bounded_reads == 1,
                "expected abstract null slot rejected");
        });
        run("abstract_nonnull_slot_rejected", [] {
            Fixture f; f.method.token = 0x06000002; f.method.flags |= 0x400; f.method.entry_rva = 0;
            f.write64(f.module.array_rva + 8, 1);
            require(!verify_slot_and_code(f.memory, f.module, f.method).verified, "nonnull abstract slot accepted");
        });
        run("unexpected_normal_null_profile_rejected", [] {
            Fixture f; f.method.token = 0x06000002; f.method.entry_rva = 0;
            require(!verify_slot_and_code(f.memory, f.module, f.method).verified, "normal null profile accepted");
        });
        run("zero_token_rid_rejected_before_read", [] {
            Fixture f; f.method.token = 0x06000000;
            require(!verify_slot_and_code(f.memory, f.module, f.method).verified && f.memory.bounded_reads == 0,
                "zero token RID read memory");
        });
        run("rid_outside_module_rejected_before_read", [] {
            Fixture f; f.method.token = 0x06000003;
            require(!verify_slot_and_code(f.memory, f.module, f.method).verified && f.memory.bounded_reads == 0,
                "outside token RID read memory");
        });
        run("foreign_token_table_rejected", [] {
            Fixture f; f.method.token = 0x04000001;
            require(!verify_slot_and_code(f.memory, f.module, f.method).verified, "nonmethod token accepted");
        });
        run("base_address_overflow_rejected_before_read", [] {
            Fixture f; f.memory.base = std::numeric_limits<std::uintptr_t>::max() - 8;
            require(!verify_module(f.memory, f.module).verified && f.memory.bounded_reads == 0,
                "overflowed module address read memory");
        });
        run("overlapping_load_ranges_rejected_before_read", [] {
            Fixture f; f.programs[1] = f.programs[0];
            require(!verify_module(f.memory, f.module).verified && f.memory.bounded_reads == 0,
                "ambiguous module range was read");
        });
        run("bss_only_range_is_not_read", [] {
            Fixture f; f.programs[0].p_filesz = 0x100;
            require(!verify_module(f.memory, f.module).verified && f.memory.bounded_reads == 0,
                "BSS-only prefix was read");
        });
        std::printf("PASS all %d native entry boundaries; synthetic memory; no game/VM/network\n", cases);
        return 0;
    } catch (const std::exception& error) {
        std::fprintf(stderr, "FAIL native entry fixture: %s\n", error.what());
        return 1;
    }
}
