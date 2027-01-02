#pragma once
#include "../../offlinehelper-lsposed/native/request_origin.h"
#include <algorithm>
#include <cstdlib>
#include <cstdint>
#include <map>
#include <set>
#include <sstream>
#include <stdexcept>
#include <string>
#include <vector>

namespace shopfix {
enum Group { Pools, Packs, Events, Exchanges, Clock, GroupCount };
enum Mode { Preserve, Open, Closed, Window, Automatic };
constexpr std::int64_t min_unix = 946684800, max_unix = 253402300799;
inline const char* subscription_status_fallback_key(const std::string& product, bool original_found, bool local_ready) {
    if (original_found || !local_ready) return nullptr;
    if (product == "com.heavenburnsred.subscription.lite1") return "115094001";
    if (product == "com.heavenburnsred.subscription.premium1") return "115094002";
    return nullptr;
}
inline const char* subscription_status_type_key(int type, bool local_ready = true) {
    if (!local_ready) return nullptr;
    if (type == 1) return "115094001";
    if (type == 2) return "115094002";
    return nullptr;
}
inline bool label_ok(const std::string& value) {
    if (value.empty() || value.size() > 256) return false;
    for (unsigned char c : value)
        if (!((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' || c == '.' || c == '-' || c == ':' || c == '/')) return false;
    return true;
}
inline std::vector<std::string> split(const std::string& text, char delimiter) {
    std::vector<std::string> result;
    std::size_t start = 0;
    for (;;) {
        const auto end = text.find(delimiter, start);
        result.push_back(text.substr(start, end == std::string::npos ? end : end - start));
        if (end == std::string::npos) return result;
        start = end + 1;
    }
}
inline std::int64_t integer(const std::string& text, std::int64_t low = 0, std::int64_t high = INT64_MAX) {
    if (text.empty() || text.size() > 19 || (text.size() > 1 && text[0] == '0')) throw std::runtime_error("invalid integer");
    std::int64_t result = 0;
    for (char c : text) {
        if (c < '0' || c > '9' || result > (INT64_MAX - (c - '0')) / 10) throw std::runtime_error("integer overflow");
        result = result * 10 + c - '0';
    }
    if (result < low || result > high) throw std::runtime_error("integer out of range");
    return result;
}
struct Rule {
    Mode mode = Preserve;
    std::int64_t open = 0, close = 0;
    bool auto_open = false;
    int priority = 0;
    std::string kind;
    bool active(std::int64_t now) const {
        if (mode == Open) return true;
        if (mode == Closed || mode == Preserve || (mode == Automatic && !auto_open)) return false;
        return (!open || now >= open) && (!close || now <= close);
    }
    bool expired(std::int64_t now) const { return mode == Closed || (close > 0 && now > close); }
    std::int64_t display_close(std::int64_t now) const { return mode == Closed ? now - 1 : close; }
    int remaining(std::int64_t now) const {
        if (!active(now)) return 0;
        if (!close) return INT32_MAX;
        return static_cast<int>(std::min<std::int64_t>(INT32_MAX, std::max<std::int64_t>(0, close - now + 1)));
    }
};
inline Rule rule(const std::vector<std::string>& row, std::size_t offset) {
    Rule result;
    result.mode = static_cast<Mode>(integer(row.at(offset), Open, Automatic));
    result.open = integer(row.at(offset + 1), 0, max_unix);
    result.close = integer(row.at(offset + 2), 0, max_unix);
    if (result.open && result.close && result.close < result.open) throw std::runtime_error("reversed window");
    if ((result.mode == Open || result.mode == Closed) && (result.open || result.close)) throw std::runtime_error("non-window bounds");
    if (result.mode == Window && !result.open && !result.close) throw std::runtime_error("empty window");
    return result;
}
struct Pool { Rule window; bool automatic = false; std::string release; };
struct Pack { bool active = false, sold_out = false; std::int64_t open = 0, close = 0; bool known_counts = false; int limited = 0; int purchased = 0; std::string product_label;
    int remaining(int total_limit) const {
        if (!known_counts) return total_limit;
        if (limited <= 0) return total_limit;
        return std::max(0, limited - purchased);
    }
};
struct Snapshot {
    Group group = Pools;
    std::string origin;
    std::int64_t server_ms = 0, real_ms = 0, received_ms = 0;
    std::uint64_t revision = 0;
    std::map<std::int64_t, Pool> pools;
    std::map<std::string, std::vector<std::int64_t>> pool_releases;
    std::map<std::int64_t, Pack> packs;
    std::map<std::string, std::int64_t> pack_products;
    int pack_remaining(const std::string& product, int original) const {
        auto alias = pack_products.find(product);
        if (alias == pack_products.end()) return original;
        auto entry = packs.find(alias->second);
        return entry == packs.end() ? original : entry->second.remaining(original);
    }
    std::map<std::string, Rule> events, shops, releases;
    std::map<std::string, std::string> event_releases;
    std::map<std::string, std::set<std::string>> item_owners;
    void index_pool_releases() {
        pool_releases.clear();
        for (const auto& entry : pools) if (!entry.second.release.empty()) pool_releases[entry.second.release].push_back(entry.first);
    }
    bool fresh(std::int64_t ticks) const { return received_ms >= 0 && ticks >= received_ms && ticks - received_ms <= (group == Clock ? 15000 : 45000); }
    std::int64_t now(std::int64_t ticks) const { return (server_ms + ticks - received_ms) / 1000; }
    std::int64_t real(std::int64_t ticks) const { return (real_ms + ticks - received_ms) / 1000; }
    bool item_verdict(const std::string& label, std::int64_t now, bool& open) const {
        auto found = item_owners.find(label);
        if (found == item_owners.end() || found->second.empty()) return false;
        bool all_manual = true; open = false;
        for (const auto& owner : found->second) {
            auto entry = shops.find(owner);
            if (entry == shops.end() || entry->second.mode == Automatic) { all_manual = false; continue; }
            if (entry->second.active(now)) { open = true; return true; }
        }
        return all_manual;
    }
};
inline Snapshot decode_scope(const std::string& wire, std::int64_t received_ms) {
    if (wire.empty() || wire.size() > 4 * 1024 * 1024 || wire.back() == '\n' || received_ms < 0) throw std::runtime_error("invalid scope size");
    for (unsigned char c : wire) if ((c < 0x20 && c != '\n' && c != '\t') || c > 0x7e) throw std::runtime_error("non-ASCII scope");
    const auto rows = split(wire, '\n');
    if (rows.size() > 32768) throw std::runtime_error("too many scope rows");
    const auto header = split(rows[0], '\t');
    if (header.size() != 7 || header[0] != "S1") throw std::runtime_error("scope header mismatch");
    Snapshot result;
    result.group = static_cast<Group>(integer(header[1], 0, GroupCount - 1));
    result.origin = helper::local_origin(header[2]);
    if (result.origin.empty() || helper::request_url(header[2]).suffix != "/") throw std::runtime_error("scope origin mismatch");
    result.server_ms = integer(header[3], min_unix * 1000, max_unix * 1000);
    result.real_ms = integer(header[4], min_unix * 1000, max_unix * 1000);
    result.revision = static_cast<std::uint64_t>(integer(header[5]));
    const auto latency = integer(header[6], 0, 5000);
    if (std::abs(result.server_ms - result.real_ms) > 3162240000LL * 1000) throw std::runtime_error("clock offset out of range");
    // Samples are conservatively anchored at response receipt; never advance a
    // save clock by the full request duration or by the phone wall clock.
    result.received_ms = received_ms;
    (void)latency;
    for (std::size_t index = 1; index < rows.size(); ++index) {
        auto row = split(rows[index], '\t');
        if (row.empty()) throw std::runtime_error("empty scope row");
        if (result.group == Pools && row[0] == "p" && row.size() == 8) {
            const auto id = integer(row[1], 1);
            Pool value; value.automatic = integer(row[2], 0, 1) != 0;
            value.window = rule(row, 3); value.window.auto_open = integer(row[6], 0, 1) != 0; value.release = row[7];
            if (!value.release.empty() && (!label_ok(value.release) || value.release == "release.default")) throw std::runtime_error("invalid pool release");
            if (!result.pools.emplace(id, value).second) throw std::runtime_error("duplicate pool");
        } else if (result.group == Packs && row[0] == "b" && (row.size() == 6 || row.size() == 9)) {
            const auto id = integer(row[1], 1); Pack value;
            value.active = integer(row[2], 0, 1) != 0; value.sold_out = integer(row[3], 0, 1) != 0;
            value.open = integer(row[4], 0, max_unix); value.close = integer(row[5], 0, max_unix);
            if (row.size() == 9) {
                value.known_counts = true;
                value.limited = static_cast<int>(integer(row[6], 0, INT32_MAX));
                value.purchased = static_cast<int>(integer(row[7], 0, INT32_MAX));
                value.product_label = row[8];
                if (!value.product_label.empty()) {
                    if (!label_ok(value.product_label)) throw std::runtime_error("invalid pack label");
                    if (!result.pack_products.emplace(value.product_label, id).second) throw std::runtime_error("duplicate pack label");
                }
                if (value.sold_out && value.limited > 0 && value.purchased < value.limited) throw std::runtime_error("soldOut inconsistent with counts");
                if (!value.sold_out && value.limited > 0 && value.purchased >= value.limited) throw std::runtime_error("counts exceed limit but not soldOut");
            }
            if (value.open && value.close && value.close < value.open) throw std::runtime_error("reversed pack window");
            if (!result.packs.emplace(id, value).second) throw std::runtime_error("duplicate pack");
        } else if (result.group == Events && row[0] == "e" && row.size() == 7) {
            if (!label_ok(row[1]) || !label_ok(row[6]) || row[6] == "exchange") throw std::runtime_error("invalid event identity");
            Rule value = rule(row, 2); value.priority = static_cast<int>(integer(row[5], 0, INT32_MAX)); value.kind = row[6];
            if (value.mode == Automatic || !result.events.emplace(row[1], value).second) throw std::runtime_error("duplicate or automatic event override");
        } else if (result.group == Events && row[0] == "r" && row.size() == 3) {
            if (!label_ok(row[1]) || row[1] == "release.default" || !result.events.count(row[2]) || !result.event_releases.emplace(row[1], row[2]).second) throw std::runtime_error("ambiguous event release");
        } else if (result.group == Exchanges && row[0] == "x" && row.size() == 7) {
            if (!label_ok(row[1]) || (row[6] != "limited" && row[6] != "regular" && row[6] != "season" && row[6] != "lottery" && row[6] != "catalogue")) throw std::runtime_error("invalid exchange identity");
            Rule value = rule(row, 2); value.auto_open = integer(row[5], 0, 1) != 0; value.kind = row[6];
            if (!result.shops.emplace(row[1], value).second) throw std::runtime_error("duplicate exchange shop");
        } else if (result.group == Exchanges && row[0] == "i" && row.size() == 3) {
            if (!label_ok(row[1]) || !result.shops.count(row[2]) || !result.item_owners[row[1]].insert(row[2]).second) throw std::runtime_error("invalid exchange item ownership");
        } else if (result.group == Exchanges && row[0] == "z" && row.size() == 5) {
            if (!label_ok(row[1]) || row[1] == "release.default") throw std::runtime_error("invalid exchange release");
            Rule value = rule(row, 2);
            if (value.mode == Automatic || !result.releases.emplace(row[1], value).second) throw std::runtime_error("ambiguous exchange release");
        } else throw std::runtime_error("scope row does not belong to its group");
    }
    if (result.group == Pools) result.index_pool_releases();
    return result;
}
struct Settings {
    std::string origin = "http://127.0.0.1:18443";
    bool enabled = true;
    bool groups[GroupCount] = {true, true, true, true, true};
};
inline Settings decode_settings(const std::string& wire) {
    const auto rows = split(wire, '\t');
    if (rows.size() != 8 || rows[0] != "C1") throw std::runtime_error("settings header mismatch");
    Settings result; result.origin = helper::local_origin(rows[1]);
    if (result.origin.empty() || helper::request_url(rows[1]).suffix != "/") throw std::runtime_error("settings origin mismatch");
    result.enabled = integer(rows[2], 0, 1) != 0;
    for (int i = 0; i < GroupCount; ++i) result.groups[i] = integer(rows[3 + i], 0, 1) != 0;
    return result;
}
} // namespace shopfix
