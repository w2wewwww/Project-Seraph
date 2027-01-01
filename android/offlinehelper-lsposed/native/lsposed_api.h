#pragma once
#include <cstdint>
// Public native hook ABI documented by LSPosed. No framework implementation is bundled.
using HookFunType = int (*)(void*, void*, void**);
using UnhookFunType = int (*)(void*);
using NativeOnModuleLoaded = void (*)(const char*, void*);
struct NativeAPIEntries { std::uint32_t version; HookFunType hook_func; UnhookFunType unhook_func; };
