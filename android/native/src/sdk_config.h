#pragma once

#include "sdk_local_profile.h"
#include <string>
#include <cstring>
#include <cstdint>

namespace seraph {
// This deliberately narrow schema never accepts arbitrary JSON options. No
// source credential, opaque initializer value or exception text enters it.
struct SdkLocalConfig {
    std::string instance;
    std::string consumer;
    std::string secret;
    std::string origin;
    std::string game_api_origin;
    std::string game_server_public_key;
    // Runtime-only installed resource destinations; never private JSON fields.
    std::string catalog_hash_uri;
    std::string catalog_binary_uri;
    std::string resource_version;
    std::string resource_catalog_id;
    bool bundle_cache_enabled = false;
    bool official_cdn_enabled = false;
};
inline bool valid_sdk_private_metadata(bool regular, std::uint64_t owner,
    std::uint64_t process_owner, unsigned permissions, std::uint64_t links,
    std::int64_t bytes) noexcept {
    return regular && owner == process_owner && permissions == 0600 &&
        links == 1 && bytes > 0 && static_cast<std::uint64_t>(bytes) <= sdk_profile::kPrivateLimit;
}
namespace sdk_config_detail {
class Parser {
public:
    explicit Parser(const std::string& text) : text_(text) {}
    bool parse(SdkLocalConfig& output) {
        if (text_.empty() || text_.size() > sdk_profile::kPrivateLimit) return false;
        for (unsigned char c : text_) if (c == 0 || c > 127) return false;
        if (!take('{')) return false;
        std::uint32_t seen = 0;
        SdkLocalConfig candidate;
        for (unsigned i = 0; i < 9; ++i) {
            std::string key;
            if (!string(key, 64) || !take(':')) return false;
            unsigned bit = 32;
            bool value = false;
            if (key == "schemaVersion") { bit = 0; value = literal("1"); }
            else if (key == "kind") { bit = 1; value = exact("seraph-android-sdk-client"); }
            // sdkMode already selects this transport. Keep reading the legacy
            // Boolean without making a prepared manager config block startup.
            else if (key == "enabled") { bit = 2; value = literal("true") || literal("false"); }
            else if (key == "instanceId") {
                bit = 3;
                value = string(candidate.instance, 128) && !candidate.instance.empty();
            }
            else if (key == "packageName") { bit = 4; value = exact(sdk_profile::kPackage); }
            else if (key == "clientFingerprint") { bit = 5; value = fingerprint(); }
            else if (key == "serverUrl") { bit = 6; value = string(candidate.origin, 128) && candidate.origin == sdk_profile::kOrigin; }
            else if (key == "consumerKey") { bit = 7; value = string(candidate.consumer, 128) && !candidate.consumer.empty(); }
            else if (key == "consumerSecret") { bit = 8; value = string(candidate.secret, 64) && hex64(candidate.secret); }
            if (bit >= 9 || !value || (seen & (1u << bit))) return false;
            seen |= 1u << bit;
            if (i < 8 && !take(',')) return false;
        }
        if (!take('}') || seen != 511u) return false;
        whitespace();
        if (cursor_ != text_.size()) return false;
        output = std::move(candidate);
        return true;
    }
private:
    const std::string& text_;
    std::size_t cursor_ = 0;
    void whitespace() {
        while (cursor_ < text_.size()) {
            char c = text_[cursor_];
            if (c != ' ' && c != '\r' && c != '\n' && c != '\t') break;
            ++cursor_;
        }
    }
    bool take(char c) {
        whitespace();
        if (cursor_ == text_.size() || text_[cursor_] != c) return false;
        ++cursor_; return true;
    }
    bool literal(const char* value) {
        whitespace();
        const auto size = std::strlen(value);
        if (size > text_.size() - cursor_ || text_.compare(cursor_, size, value) != 0) return false;
        cursor_ += size; return true;
    }
    bool string(std::string& out, std::size_t bound) {
        if (!take('"')) return false;
        out.clear();
        while (cursor_ < text_.size()) {
            unsigned char c = text_[cursor_++];
            if (c == '"') return true;
            // Android JSONObject escapes URL slashes. Decode the printable
            // JSON escapes before comparing values and applying length limits.
            if (c == '\\') {
                if (cursor_ == text_.size()) return false;
                c = text_[cursor_++];
                if (c != '/' && c != '\\' && c != '"') return false;
            }
            if (c < 32 || c > 126 || out.size() == bound) return false;
            out += static_cast<char>(c);
        }
        return false;
    }
    bool exact(const char* expected) {
        std::string value;
        return string(value, 128) && value == expected;
    }
    static bool hex(const std::string& value, std::size_t size) {
        if (value.size() != size) return false;
        for (char c : value) if (!((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f'))) return false;
        return true;
    }
    static bool hex64(const std::string& value) { return hex(value, 64); }
    bool number(std::uint64_t minimum, std::uint64_t maximum) {
        whitespace(); const auto start = cursor_; std::uint64_t value = 0;
        while (cursor_ < text_.size() && text_[cursor_] >= '0' && text_[cursor_] <= '9') {
            const auto digit = static_cast<unsigned>(text_[cursor_] - '0');
            if (value > (maximum - digit) / 10) return false;
            value = value * 10 + digit; ++cursor_;
        }
        return cursor_ != start && value >= minimum && value <= maximum &&
            (cursor_ == start + 1 || text_[start] != '0');
    }
    bool version() {
        std::string value;
        if (!string(value, 64) || value.empty() || value.find("..") != std::string::npos) return false;
        const char first = value[0];
        if (!((first >= 'a' && first <= 'z') || (first >= 'A' && first <= 'Z') || (first >= '0' && first <= '9'))) return false;
        for (char c : value) if (!((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') ||
            (c >= '0' && c <= '9') || c == '.' || c == '_' || c == '+' || c == '-')) return false;
        return true;
    }
    bool digest(std::size_t size) { std::string value; return string(value, size) && hex(value, size); }
    bool build_id() {
        std::string value;
        return string(value, 128) && value.size() >= 8 && value.size() % 2 == 0 && hex(value, value.size());
    }
    bool fingerprint() {
        if (!take('{')) return false;
        unsigned seen = 0;
        for (unsigned i = 0; i < 6; ++i) {
            std::string key;
            if (!string(key, 64) || !take(':')) return false;
            unsigned bit = 32; bool value = false;
            if (key == "versionName") { bit = 0; value = version(); }
            else if (key == "versionCode") { bit = 1; value = number(1, 0x7fffffffffffffffULL); }
            else if (key == "metadataVersion") { bit = 2; value = number(1, 1024); }
            else if (key == "il2cppBuildId") { bit = 3; value = build_id(); }
            else if (key == "il2cppSha256") { bit = 4; value = digest(64); }
            else if (key == "metadataSha256") { bit = 5; value = digest(64); }
            if (bit >= 6 || !value || (seen & (1u << bit))) return false;
            seen |= 1u << bit;
            if (i < 5 && !take(',')) return false;
        }
        return seen == 63u && take('}');
    }
};
} // namespace sdk_config_detail
inline bool parse_sdk_local_config(const std::string& text, SdkLocalConfig& output) {
    return sdk_config_detail::Parser(text).parse(output);
}
} // namespace seraph
