#pragma once
#include "policy.h"
#include <set>
#include <sstream>

namespace helper {
inline bool decimal(const std::string& text, std::int64_t& value) {
    if (text.empty() || text.size() > 19 || (text.size() > 1 && text[0] == '0')) return false;
    value = 0;
    for (const char ch : text) {
        if (ch < '0' || ch > '9' || value > (INT64_MAX - (ch - '0')) / 10) return false;
        value = value * 10 + ch - '0';
    }
    return true;
}
inline bool deck_decimal(const std::string& text, std::int64_t& value) {
    const bool negative = !text.empty() && text[0] == '-';
    if (!decimal(negative ? text.substr(1) : text, value) || value > INT32_MAX || (negative && value == 0)) return false;
    if (negative) value = -value;
    return valid_deck_index(static_cast<int>(value));
}
inline bool decode_config(const std::string& text, Config& result) {
    if (text.empty() || text.size() > 65536) return false;
    for (unsigned char ch : text) if ((ch < 0x20 && ch != '\n') || ch > 0x7e) return false;
    std::istringstream stream(text);
    std::string line;
    if (!std::getline(stream, line) || line != "SERAPH-OH/1") return false;
    Config next;
    std::set<std::string> seen;
    while (std::getline(stream, line)) {
        if (line.empty()) return false;
        const auto separator = line.find('=');
        if (separator == std::string::npos) return false;
        const auto key = line.substr(0, separator), value = line.substr(separator + 1);
        if (key == "row") {
            std::istringstream row(value);
            std::string item;
            std::array<std::int64_t, 12> values{};
            for (std::size_t column = 0; column < values.size(); ++column)
                if (!std::getline(row, item, ',') || !(column == 0 ? deck_decimal(item, values[column]) : decimal(item, values[column]))) return false;
            if (std::getline(row, item, ',') || (!value.empty() && value.back() == ',') ||
                values[1] > 5 || values[3] > 1 || next.styles.size() >= 6 * kMaximumDecks) return false;
            Style style;
            style.deck = static_cast<int>(values[0]); style.position = static_cast<int>(values[1]);
            style.id = values[2]; style.enabled = values[3] == 1;
            for (std::size_t index = 0; index < 8; ++index) {
                if (values[index + 4] > INT32_MAX) return false;
                style.values[index] = static_cast<int>(values[index + 4]);
            }
            next.styles.push_back(style);
            continue;
        }
        if (!seen.insert(key).second) return false;
        if (key == "origin") { next.origin = value; continue; }
        std::int64_t number = 0;
        if (!decimal(value, number) || number > INT32_MAX) return false;
        const int integer = static_cast<int>(number);
        if (key == "sp") next.sp = integer;
        else if (key == "power") next.power = integer;
        else if (key == "endurance") next.endurance = integer;
        else {
            if (integer > 1) return false;
            if (key == "enabled") next.enabled = integer == 1;
            else if (key == "stats") next.stats = integer == 1;
            else if (key == "dungeon") next.dungeon = integer == 1;
            else if (key == "arcade") next.arcade = integer == 1;
            else if (key == "arcadeOverride") next.arcade_override = integer == 1;
            else return false;
        }
    }
    if (seen != std::set<std::string>{"enabled", "origin", "stats", "sp", "dungeon", "arcade", "arcadeOverride", "power", "endurance"} || !valid(next)) return false;
    result = std::move(next);
    return true;
}
inline std::string encode_config(const Config& config) {
    if (!valid(config)) return {};
    std::ostringstream out;
    out << "SERAPH-OH/1\nenabled=" << config.enabled << "\norigin=" << config.origin
        << "\nstats=" << config.stats << "\nsp=" << config.sp << "\ndungeon=" << config.dungeon
        << "\narcade=" << config.arcade << "\narcadeOverride=" << config.arcade_override
        << "\npower=" << config.power << "\nendurance=" << config.endurance << '\n';
    for (const auto& row : config.styles) {
        out << "row=" << row.deck << ',' << row.position << ',' << row.id << ',' << row.enabled;
        for (const auto value : row.values) out << ',' << value;
        out << '\n';
    }
    return out.str();
}
}
