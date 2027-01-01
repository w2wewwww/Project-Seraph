#pragma once
#include "deck_policy.h"
#include <algorithm>
#include <array>
#include <cmath>
#include <cstdint>
#include <limits>
#include <set>
#include <string>
#include <vector>

namespace helper {
constexpr const char* kTarget = "com.heavenburnsred.seraph";
struct Style {
    int deck = 0;
    int position = 0;
    std::int64_t id = 0;
    bool enabled = false;
    std::array<int, 8> values{};
};
struct Config {
    bool enabled = false, stats = false, dungeon = false, arcade = false, arcade_override = false;
    int sp = 0, power = 1500, endurance = 1500;
    std::string origin = "http://127.0.0.1:18443";
    std::vector<Style> styles;
};
inline std::string local_origin(const std::string& input) {
    if (input.size() > 256 || input.find_first_of(" @?#\\") != std::string::npos) return {};
    std::string text = input;
    for (auto& ch : text) {
        const auto byte = static_cast<unsigned char>(ch);
        if (byte < 0x21 || byte > 0x7e) return {};
        if (ch >= 'A' && ch <= 'Z') ch = static_cast<char>(ch - 'A' + 'a');
    }
    std::size_t start = 0;
    if (text.rfind("http://", 0) == 0) start = 7;
    else if (text.rfind("https://", 0) == 0) start = 8;
    else return {};
    const auto slash = text.find('/', start);
    const std::string authority = text.substr(start, slash == std::string::npos ? slash : slash - start);
    std::string host, port;
    if (authority.rfind("[::1]", 0) == 0) {
        host = "[::1]";
        if (authority.size() > 5) { if (authority[5] != ':') return {}; port = authority.substr(6); }
    } else {
        auto colon = authority.find(':');
        host = authority.substr(0, colon);
        if (colon != std::string::npos) port = authority.substr(colon + 1);
        if (host != "localhost" && host != "127.0.0.1") return {};
    }
    if (!port.empty()) {
        if (port.size() > 5 || port.find_first_not_of("0123456789") != std::string::npos) return {};
        unsigned number = 0; for (char c : port) number = number * 10 + static_cast<unsigned>(c - '0');
        if (number == 0 || number > 65535) return {};
        port = std::to_string(number);
    } else if (!authority.empty() && authority.back() == ':') return {};
    if (port.empty()) port = start == 7 ? "80" : "443";
    return text.substr(0, start) + host + ":" + port;
}
inline bool local_allowed(const Config& c, const std::string& actual) {
    const auto expected = local_origin(c.origin);
    return c.enabled && !expected.empty() && expected == local_origin(actual);
}
inline int ability_column(int value) {
    switch (value) { case 1: return 0; case 0: return 1; case 3: return 2; case 5: return 3;
        case 8: return 4; case 6: return 5; case 4: return 6; case 7: return 7; default: return -1; }
}
inline int saturate(std::int64_t value) {
    return static_cast<int>(std::clamp(value, static_cast<std::int64_t>(INT32_MIN), static_cast<std::int64_t>(INT32_MAX)));
}
inline int arcade_parameter(int basis, int rate, int percent, int flat, bool ability) {
    // Keep the Steam plugin's single precision, ceiling, then integer multiplier order.
    const float ratio = static_cast<float>(rate) + 100.0f;
    const float product = ratio * static_cast<float>(basis);
    const float scaled = product / 100.0f;
    const double ceiling = std::ceil(static_cast<double>(scaled));
    std::int64_t value = static_cast<std::int64_t>(std::clamp(ceiling, static_cast<double>(INT32_MIN), static_cast<double>(INT32_MAX)));
    if (ability) value = value * (10000LL + percent) / 10000LL + flat;
    return saturate(value);
}
inline std::int64_t scale_gauge(std::int64_t current, std::int64_t old_max, std::int64_t new_max) {
    if (current <= 0 || new_max <= 0) return 0;
    if (old_max <= 0) return std::min(current, new_max);
    const long double scaled = std::ceil(static_cast<long double>(current) * new_max / old_max);
    if (scaled >= new_max) return new_max;
    return std::max<std::int64_t>(1, static_cast<std::int64_t>(scaled));
}
inline bool valid(const Config& c) {
    if (local_origin(c.origin).empty() || c.sp < 0 || c.sp > 2 || c.power < 0 || c.power > 1000000 ||
        c.endurance < 0 || c.endurance > 1000000 || c.styles.size() > 6 * kMaximumDecks) return false;
    std::set<int> decks;
    for (std::size_t i = 0; i < c.styles.size(); ++i) {
        const auto& s = c.styles[i];
        if (!valid_deck_index(s.deck) || s.position < 0 || s.position >= 6 || s.id < 0 || (s.enabled && s.id == 0)) return false;
        decks.insert(s.deck);
        if (decks.size() > kMaximumDecks) return false;
        for (std::size_t j = 0; j < 8; ++j)
            if (s.values[j] < (j < 2 && s.id > 0 ? 1 : 0) || s.values[j] > (j < 2 ? 10000000 : 1000000)) return false;
        for (std::size_t j = 0; j < i; ++j)
            if (c.styles[j].deck == s.deck && (c.styles[j].position == s.position || (s.id > 0 && c.styles[j].id == s.id))) return false;
    }
    return true;
}
}
