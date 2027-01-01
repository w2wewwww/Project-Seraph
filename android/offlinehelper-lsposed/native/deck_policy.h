#pragma once
#include <cstddef>
#include <cstdint>
#include <limits>
#include <string>

namespace helper {
// This value is a command, never a game deck identity. Negative game indices
// (including fixed decks) retain their original meaning in settings and reads.
constexpr int kCaptureAll = std::numeric_limits<std::int32_t>::min();
constexpr std::size_t kMaximumDecks = 64;
constexpr std::size_t kMaximumCatalogDecks = 128;
inline bool valid_deck_index(int index) { return index != kCaptureAll; }
inline std::string deck_label(int index) {
    if (index == -10) return "异时层中央";
    if (index >= -18 && index <= -11) return "异时层卫星 " + std::to_string(-index - 10);
    if (index >= -34 && index <= -30) return "交替队伍 " + std::to_string(-index - 29);
    if (index >= -38 && index <= -35) return "连续战斗队伍 " + std::to_string(-index - 34);
    if (index == -19) return "变量挑战";
    if (index >= 0) return "编组 " + std::to_string(static_cast<std::int64_t>(index) + 1);
    return "队伍 " + std::to_string(index);
}
} // namespace helper
