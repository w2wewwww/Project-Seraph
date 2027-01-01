#pragma once
#include <cstddef>
#include "client_build_profile.h"
namespace seraph::sdk_profile {
inline constexpr const char* kPackage = "com.heavenburnsred.seraph";
inline constexpr const char* kInstance = "e5429433e44e468a85edf83d9cbd05e7";
inline constexpr const char* kConsumer = "seraph-android-test";
inline constexpr const char* kOrigin = "http://127.0.0.1:18767";
inline constexpr const char* kVersion = client_build::kVersion;
inline constexpr int kVersionCode = client_build::kVersionCode;
inline constexpr const char* kBuildId = client_build::kBuildId;
inline constexpr const char* kIl2cppSha = client_build::kIl2cppSha;
inline constexpr const char* kMetadataSha = client_build::kMetadataSha;
inline constexpr const char* kPrivateFile = "seraph-sdk-client.json";
inline constexpr std::size_t kPrivateLimit = 4096;
}
