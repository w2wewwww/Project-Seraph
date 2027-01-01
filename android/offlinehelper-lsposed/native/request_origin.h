#pragma once
#include "policy.h"
#include <string>

namespace helper {
struct HttpRequestUrl {
    std::string origin, suffix;
    explicit operator bool() const { return !origin.empty(); }
};

// Keep path/query bytes only in transient memory. Diagnostics publish origins
// and counters, never request paths, query values, headers or response bodies.
inline HttpRequestUrl request_url(const std::string& input) {
    if (input.empty() || input.size() > 8192) return {};
    for (unsigned char byte : input)
        if (byte < 0x21 || byte > 0x7e || byte == '\\' || byte == '#') return {};
    const auto separator = input.find("://");
    if (separator == std::string::npos) return {};
    std::string scheme = input.substr(0, separator);
    for (auto& ch : scheme) if (ch >= 'A' && ch <= 'Z') ch += 'a' - 'A';
    if (scheme != "http" && scheme != "https") return {};
    const auto begin = separator + 3, end = input.find_first_of("/?", begin);
    std::string authority = input.substr(begin, end == std::string::npos ? end : end - begin);
    if (authority.empty() || authority.find('@') != std::string::npos) return {};
    for (auto& ch : authority) if (ch >= 'A' && ch <= 'Z') ch += 'a' - 'A';
    std::string host, port;
    if (authority.front() == '[') {
        const auto closing = authority.find(']');
        if (closing == std::string::npos || closing == 1) return {};
        host = authority.substr(0, closing + 1);
        for (std::size_t index = 1; index < closing; ++index)
            if (!((host[index] >= '0' && host[index] <= '9') ||
                    (host[index] >= 'a' && host[index] <= 'f') || host[index] == ':' || host[index] == '.')) return {};
        if (closing + 1 < authority.size()) {
            if (authority[closing + 1] != ':') return {};
            port = authority.substr(closing + 2);
            if (port.empty()) return {};
        }
    } else {
        const auto colon = authority.find(':');
        host = authority.substr(0, colon);
        if (host.empty() || host.front() == '.' || host.back() == '.') return {};
        for (unsigned char ch : host)
            if (!((ch >= '0' && ch <= '9') || (ch >= 'a' && ch <= 'z') || ch == '.' || ch == '-')) return {};
        if (colon != std::string::npos) {
            port = authority.substr(colon + 1);
            if (port.empty()) return {};
        }
    }
    if (port.empty()) port = scheme == "http" ? "80" : "443";
    else {
        if (port.size() > 5 || port.find_first_not_of("0123456789") != std::string::npos) return {};
        unsigned value = 0; for (char ch : port) value = value * 10 + static_cast<unsigned>(ch - '0');
        if (!value || value > 65535) return {};
        port = std::to_string(value);
    }
    std::string suffix = end == std::string::npos ? "/" : input.substr(end);
    if (suffix.front() == '?') suffix.insert(0, "/");
    return {scheme + "://" + host + ":" + port, suffix};
}

inline bool game_request_suffix(const std::string& base_uri, const std::string& input, std::string& suffix) {
    const auto base = request_url(base_uri), request = request_url(input);
    if (!base || !request || base_uri.size() > 256 || base.suffix.find('?') != std::string::npos ||
            base.origin != request.origin || request.suffix.compare(0, base.suffix.size(), base.suffix) != 0) return false;
    if (base.suffix.back() != '/' && request.suffix.size() > base.suffix.size() &&
            request.suffix[base.suffix.size()] != '/' && request.suffix[base.suffix.size()] != '?') return false;
    suffix = request.suffix;
    return true;
}

inline std::string final_game_origin(const std::string& expected_suffix, const std::string& final_url) {
    const auto actual = request_url(final_url);
    if (!actual || actual.suffix != expected_suffix) return {};
    return local_origin(actual.origin);
}
} // namespace helper
