#pragma once
#include <string>
#include <string_view>

namespace seraph::resource_version {
inline bool valid(std::string_view text) noexcept {
    const auto alnum = [](char c) { return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9'); };
    if (text.empty() || text.size() > 64 || !alnum(text.front()) || text.find("..") != std::string_view::npos) return false;
    for (char c : text) if (!alnum(c) && c != '.' && c != '_' && c != '+' && c != '-') return false;
    return true;
}
inline bool catalog_id(std::string_view value) noexcept {
    if (value.size() != 40) return false;
    for (char c : value) if (!((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f'))) return false;
    return true;
}
inline bool selection(std::string_view version, std::string_view catalog) noexcept {
    return valid(version) && catalog_id(catalog);
}
}
