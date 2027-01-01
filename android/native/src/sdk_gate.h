#pragma once

#include <jni.h>
#include <string>
#include "entry_probe_memory.h"

namespace seraph {
jstring sdk_expected_profile(JNIEnv*, jclass) noexcept;
jstring sdk_client_patch_id(JNIEnv*, jclass) noexcept;
jstring sdk_auth_scope(JNIEnv*, jclass) noexcept;
jint sdk_publish(JNIEnv*, jclass, jstring files_dir, jboolean sdk_mode,
    jboolean network_enabled, jboolean redirect_enabled, jboolean official_cdn_enabled,
    jstring game_api_origin,
    jstring game_server_public_key, jstring resource_version, jstring resource_catalog_id) noexcept;
std::string sdk_status_json();
void sdk_cancel() noexcept;
bool sdk_entry_owned_protection(const entry_probe::ModuleMemory&, const entry_probe::MethodProfile&) noexcept;
bool sdk_game_hook_installed(const entry_probe::MethodProfile&) noexcept;
bool sdk_game_method_abi_verified(const entry_probe::MethodProfile&) noexcept;
bool sdk_game_hooks_installed() noexcept;
bool sdk_game_abi_verified() noexcept;
bool sdk_offline_redirect_observed() noexcept;
} // namespace seraph
