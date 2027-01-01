#pragma once
#include "runtime_support.h"
#include "gc_handle.h"
#include <cstring>
#include <functional>
#include <stdexcept>
#include <unordered_map>

namespace helper {
struct Api {
    void* (*domain_get)() = nullptr;
    void** (*domain_assemblies)(void*, std::size_t*) = nullptr;
    void* (*assembly_image)(void*) = nullptr;
    const char* (*image_name)(void*) = nullptr;
    void* (*class_from_name)(void*, const char*, const char*) = nullptr;
    void* (*class_methods)(void*, void**) = nullptr;
    void* (*class_field)(void*, const char*) = nullptr;
    const char* (*class_name)(void*) = nullptr;
    const char* (*class_namespace)(void*) = nullptr;
    void* (*class_image)(void*) = nullptr;
    bool (*assignable)(void*, void*) = nullptr;
    void* (*object_class)(void*) = nullptr;
    void* (*object_unbox)(void*) = nullptr;
    const char* (*method_name)(void*) = nullptr;
    void* (*method_class)(void*) = nullptr;
    std::uint32_t (*method_param_count)(void*) = nullptr;
    const void* (*method_param)(void*, std::uint32_t) = nullptr;
    const void* (*method_return)(void*) = nullptr;
    std::uint32_t (*method_flags)(void*, std::uint32_t*) = nullptr;
    bool (*method_generic)(void*) = nullptr;
    bool (*method_inflated)(void*) = nullptr;
    const void* (*field_type)(void*) = nullptr;
    void* (*field_parent)(void*) = nullptr;
    std::uint32_t (*field_flags)(void*) = nullptr;
    std::size_t (*field_offset)(void*) = nullptr;
    void (*field_get)(void*, void*, void*) = nullptr;
    void (*field_set)(void*, void*, void*) = nullptr;
    void (*field_static_get)(void*, void*) = nullptr;
    char* (*type_name)(const void*) = nullptr;
    bool (*type_byref)(const void*) = nullptr;
    void (*free_memory)(void*) = nullptr;
    void* (*invoke)(void*, void*, void**, void**) = nullptr;
    std::int32_t (*string_length)(void*) = nullptr;
    const char16_t* (*string_chars)(void*) = nullptr;
    GcHandle (*gc_new)(void*, bool) = nullptr;
    void* (*gc_target)(GcHandle) = nullptr;
    void (*gc_free)(GcHandle) = nullptr;
};

struct Method { void* info = nullptr; void* entry = nullptr; void* owner = nullptr; bool is_static = false; std::string label; bool shared_on_owner = false; };
struct Field { void* info = nullptr; void* owner = nullptr; bool is_static = false; std::string label; };
class Resolver {
    Api& api_;
    const ModuleMemory& memory_;
    std::unordered_map<std::string, void*> images_;
public:
    Resolver(Api& api, const ModuleMemory& memory) : api_(api), memory_(memory) {
        void* domain = api_.domain_get(); std::size_t count = 0;
        if (!domain) throw std::runtime_error("初始化返回成功后仍无 IL2CPP domain");
        auto assemblies = api_.domain_assemblies(domain, &count);
        if (!assemblies || !count || count > 4096) throw std::runtime_error("程序集列表无效");
        for (std::size_t index = 0; index < count; ++index) {
            auto image = api_.assembly_image(assemblies[index]);
            const char* name = image ? api_.image_name(image) : nullptr;
            if (!name || std::strlen(name) > 256 || !images_.emplace(name, image).second) throw std::runtime_error("程序集名称重复或无效");
        }
    }
    void* klass(const std::string& image, const std::string& name_space, const std::string& name) {
        auto found = images_.find(image);
        if (found == images_.end()) throw std::runtime_error("缺少程序集：" + image);
        void* result = api_.class_from_name(found->second, name_space.c_str(), name.c_str());
        const char* actual_name = result ? api_.class_name(result) : nullptr;
        const char* actual_namespace = result ? api_.class_namespace(result) : nullptr;
        if (!actual_name || !actual_namespace || name != actual_name || name_space != actual_namespace || api_.class_image(result) != found->second)
            throw std::runtime_error("缺少精确类型：" + name_space + "." + name);
        return result;
    }
    std::string type(const void* value) {
        char* text = value ? api_.type_name(value) : nullptr;
        if (!text) throw std::runtime_error("类型声明为空");
        std::string result(text); api_.free_memory(text);
        if (result.empty() || result.size() > 1024) throw std::runtime_error("类型声明长度无效");
        const bool named_reference = result.back() == '&';
        const bool actual_reference = api_.type_byref(value);
        if (named_reference && !actual_reference) throw std::runtime_error("类型名称与真实 byref 标志不一致");
        if (actual_reference && !named_reference) result += '&';
        return result;
    }
    Method method(void* klass, const std::string& name, const std::string& result,
        const std::vector<std::string>& parameters = {}, bool is_static = false, bool constructed_reader = false) {
        void* iterator = nullptr; Method chosen; bool ended = false;
        std::unordered_map<void*, std::size_t> entry_occurrences;
        for (std::size_t index = 0; index < 4096; ++index) {
            void* item = api_.class_methods(klass, &iterator);
            if (!item) { ended = true; break; }
            if (api_.method_class(item) == klass) {
                void* pointer = nullptr; std::memcpy(&pointer, item, sizeof(pointer));
                if (pointer) ++entry_occurrences[pointer];
            }
            const char* actual_name = api_.method_name(item);
            if (!actual_name || name != actual_name || api_.method_param_count(item) != parameters.size()) continue;
            Declaration declaration; declaration.name = actual_name; declaration.result = type(api_.method_return(item));
            declaration.flags = api_.method_flags(item, nullptr); declaration.exact_owner = api_.method_class(item) == klass;
            declaration.generic = api_.method_generic(item); declaration.inflated = api_.method_inflated(item);
            // Exact constructed List<T> readers run through runtime_invoke. Their
            // shared generic entries are never passed to add() or detoured.
            if (constructed_reader) declaration.inflated = false;
            for (std::size_t parameter = 0; parameter < parameters.size(); ++parameter) declaration.parameters.push_back(type(api_.method_param(item, static_cast<std::uint32_t>(parameter))));
            if (!matches(declaration, name, result, parameters, is_static)) continue;
            if (chosen.info) throw std::runtime_error("方法声明有歧义：" + name);
            void* entry = nullptr; std::memcpy(&entry, item, sizeof(entry));
            if (reinterpret_cast<std::uintptr_t>(entry) % 4 || !memory_.contains(entry, 16, true)) throw std::runtime_error("方法原生入口不属于当前 ARM64 模块：" + name);
            chosen = {item, entry, klass, is_static, name};
        }
        if (!ended || !chosen.info) throw std::runtime_error("缺少精确方法签名：" + name);
        chosen.shared_on_owner = entry_occurrences[chosen.entry] != 1;
        return chosen;
    }
    Field field(void* klass, const std::string& name, const std::string& result, bool is_static = false, bool literal = false) {
        void* item = api_.class_field(klass, name.c_str());
        if (!item || api_.field_parent(item) != klass || type_name(type(api_.field_type(item))) != result)
            throw std::runtime_error("缺少精确字段：" + name);
        const auto flags = api_.field_flags(item);
        if (((flags & 0x10u) != 0) != is_static || ((flags & 0x40u) != 0) != literal || (!is_static && (api_.field_offset(item) < 16 || api_.field_offset(item) > 65536)))
            throw std::runtime_error("字段存储声明改变：" + name);
        return {item, klass, is_static, name};
    }
    void enum_values(void* klass, const std::string& type_name, const std::vector<std::pair<std::string, int>>& values) {
        for (const auto& expected : values) {
            Field item = field(klass, expected.first, type_name, true, true); int actual = INT32_MIN;
            api_.field_static_get(item.info, &actual);
            if (actual != expected.second) throw std::runtime_error("枚举含义改变：" + expected.first);
        }
    }
};
}
