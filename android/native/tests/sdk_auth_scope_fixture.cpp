#include "../src/sdk_auth_scope.h"
#include <cstdio>
#include <stdexcept>

namespace {
unsigned checks = 0;
void require(bool value) {
    ++checks;
    if (!value) throw std::runtime_error("SDK auth storage scope boundary failed");
}
}

int main() {
    try {
        using seraph::sdk_auth::scope;
        const std::string origin = "http://127.0.0.1:18767";
        const auto baseline = scope("fixture-instance", origin, "fixture-consumer");
        // Independent Python hashlib vector with big-endian 32-bit length framing.
        require(baseline == "9189495c8807186e37c42b440379de4b9a348720bd6b14e7d22fb74eb4f096a2");
        require(scope("fixture-instance", origin, "fixture-consumer") == baseline);
        require(scope("other-instance", origin, "fixture-consumer") != baseline);
        require(scope("fixture-instance", "http://127.0.0.1:18768", "fixture-consumer") != baseline);
        require(scope("fixture-instance", origin, "other-consumer") != baseline);
        require(scope("ab", "c", "d") != scope("a", "bc", "d"));
        require(scope("a|b", "c", "d") != scope("a", "b|c", "d"));
        require(scope("", origin, "consumer").empty());
        require(scope("instance", "", "consumer").empty());
        require(scope("instance", origin, "").empty());
        require(scope(std::string(129, 'a'), origin, "consumer").empty());
        require(scope("instance", std::string(129, 'a'), "consumer").empty());
        require(scope("instance", origin, std::string(129, 'a')).empty());
        require(scope("instance\n", origin, "consumer").empty());
        require(scope(std::string("instance\0", 9), origin, "consumer").empty());
        require(scope("instance", origin, std::string(1, '\x80')).empty());
        require(scope(std::string(128, 'a'), origin, "consumer").size() == 64);
        std::printf("SDK auth storage scope checks=%u\n", checks);
        return 0;
    } catch (const std::exception& error) {
        std::fprintf(stderr, "%s\n", error.what());
        return 1;
    }
}
