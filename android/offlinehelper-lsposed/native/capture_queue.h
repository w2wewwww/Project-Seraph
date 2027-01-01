#pragma once
#include "deck_policy.h"
#include <cstdint>
#include <set>
#include <string>
#include <vector>

namespace helper {

// Protected by the runtime's capture mutex. Only natural game callbacks read teams.
struct CaptureQueue {
    std::uint64_t sequence = 0;
    int target = kCaptureAll, next = kCaptureAll, scanned = 0;
    bool pending = false;
    std::vector<int> requested;
    std::vector<int> populated, empty, failed;
    std::string error;

    bool request(int deck, const std::vector<int>& catalog = {}) {
        std::vector<int> selection;
        if (deck != kCaptureAll) selection.push_back(deck);
        else if (!catalog.empty()) selection = catalog;
        else for (int index = 0; index < 24; ++index) selection.push_back(index);
        std::set<int> unique;
        if (selection.size() > kMaximumCatalogDecks) return false;
        for (int index : selection) if (!valid_deck_index(index) || !unique.insert(index).second) return false;
        ++sequence;
        requested = std::move(selection);
        target = deck; next = requested.front(); scanned = 0; pending = true;
        populated.clear(); empty.clear(); failed.clear(); error.clear();
        return true;
    }
    bool matches(std::uint64_t id, int deck) const {
        return pending && sequence == id && next == deck;
    }
    bool finish(std::uint64_t id, int deck, bool has_members, const std::string& failure = "") {
        if (!matches(id, deck)) return false;
        ++scanned;
        if (!failure.empty()) { failed.push_back(deck); error = failure; }
        else if (has_members) populated.push_back(deck);
        else empty.push_back(deck);
        if (static_cast<std::size_t>(scanned) < requested.size()) next = requested[scanned];
        else { next = kCaptureAll; pending = false; }
        return true;
    }
};

} // namespace helper
