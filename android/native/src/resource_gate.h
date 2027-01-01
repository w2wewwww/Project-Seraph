#pragma once

#include <jni.h>
#include <string>
#include <string_view>

namespace seraph {
// Called only by the main-process bootstrap after its Context root checks.
void configure_resource_bootstrap(bool main_process_started, bool root_verified,
    const std::string& context_external_root);
std::string resource_gate_status_json();
bool resource_installed_inputs_eligible();
// Destinations come only from the current package's verified installed inputs.
// An ineligible or cancelled gate clears both destinations and returns false.
bool resource_verified_catalog_uris(std::string& hash_uri, std::string& binary_uri);
bool resource_bundle_profile_ready();
bool resource_verified_bundle_uri(std::string_view url, std::string& uri, bool* supplemental_entry = nullptr);
jstring resource_expected_profile(JNIEnv*, jclass) noexcept;
jint resource_publish(JNIEnv*, jclass, jstring package, jstring version,
    jlong version_code, jint uid, jstring signer, jobjectArray labels,
    jobjectArray hashes, jobjectArray origins) noexcept;
jint resource_prepare_title(JNIEnv*, jclass) noexcept;
jint resource_start_worker(JNIEnv*, jclass) noexcept;
void resource_reject(JNIEnv*, jclass, jstring) noexcept;
void resource_cancel(JNIEnv*, jclass) noexcept;
} // namespace seraph
