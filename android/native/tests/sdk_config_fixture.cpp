// Host-only exact parser boundary test; all credentials are synthetic public
// fixture bytes. Does not read a private file or start any service/VM.
#include "../src/sdk_config.h"
#include <cstdio>
#include <stdexcept>
#include <functional>
namespace {
unsigned checks = 0;
void require(bool value) { ++checks; if (!value) throw std::runtime_error("sdk parser boundary failed"); }
std::string valid() {
    return std::string("{\"schemaVersion\":1,\"kind\":\"seraph-android-sdk-client\",\"enabled\":true,") +
        "\"instanceId\":\"" + seraph::sdk_profile::kInstance + "\",\"packageName\":\"" + seraph::sdk_profile::kPackage +
        "\",\"clientFingerprint\":{\"versionName\":\"6.13.0\",\"versionCode\":4696,\"metadataVersion\":31," +
        "\"il2cppBuildId\":\"" + seraph::sdk_profile::kBuildId + "\",\"il2cppSha256\":\"" + seraph::sdk_profile::kIl2cppSha +
        "\",\"metadataSha256\":\"" + seraph::sdk_profile::kMetadataSha + "\"},\"serverUrl\":\"" + seraph::sdk_profile::kOrigin +
        "\",\"consumerKey\":\"" + seraph::sdk_profile::kConsumer + "\",\"consumerSecret\":\"" + std::string(64, 'a') + "\"}";
}
void replace(std::string& text, const std::string& from, const std::string& to) {
    auto pos = text.find(from); require(pos != std::string::npos);
    text.replace(pos, from.size(), to);
}
void accept_replacement(const std::string& from, const std::string& to) {
    std::string text = valid();
    replace(text, from, to);
    seraph::SdkLocalConfig out;
    require(seraph::parse_sdk_local_config(text, out));
}
void reject_replacement(const std::string& from, const std::string& to) {
    std::string text = valid();
    replace(text, from, to);
    seraph::SdkLocalConfig out;
    require(!seraph::parse_sdk_local_config(text, out));
}
}
int main() {
    try {
        seraph::SdkLocalConfig out;
        require(seraph::parse_sdk_local_config(valid(), out));
        require(out.instance == seraph::sdk_profile::kInstance && out.consumer == seraph::sdk_profile::kConsumer && out.secret == std::string(64, 'a') && out.origin == seraph::sdk_profile::kOrigin);
        require(seraph::parse_sdk_local_config(" \n\t" + valid() + "\r\n", out));
        // The manager creates its own instance and consumer while the legacy
        // client-enabled field remains false until deployment. sdkMode is the
        // runtime opt-in, so all three differences must parse together.
        std::string manager = valid();
        replace(manager, seraph::sdk_profile::kInstance, "58ab123a168a45699c5ca938cb407332");
        replace(manager, seraph::sdk_profile::kConsumer, "seraph-android-native");
        replace(manager, "\"enabled\":true", "\"enabled\":false");
        require(seraph::parse_sdk_local_config(manager, out));
        require(out.instance == "58ab123a168a45699c5ca938cb407332" && out.consumer == "seraph-android-native" && out.secret == std::string(64, 'a') && out.origin == seraph::sdk_profile::kOrigin);
        std::string android_json = manager;
        replace(android_json, seraph::sdk_profile::kOrigin, "http:\\/\\/127.0.0.1:18767");
        replace(android_json, "seraph-android-native", "native\\/consumer\\\"key\\\\path");
        require(seraph::parse_sdk_local_config(android_json, out));
        require(out.origin == seraph::sdk_profile::kOrigin && out.consumer == "native/consumer\"key\\path");
        accept_replacement("\"enabled\":true", "\"enabled\":false");
        reject_replacement("\"enabled\":true", "\"enabled\":0");
        reject_replacement("\"enabled\":true", "\"enabled\":\"false\"");
        reject_replacement("\"schemaVersion\":1", "\"schemaVersion\":1.0");
        reject_replacement("\"schemaVersion\":1", "\"schemaVersion\":01");
        reject_replacement("\"schemaVersion\":1", "\"schemaVersion\":\"1\"");
        reject_replacement("seraph-android-sdk-client", "seraph-android-sdk-gateway");
        accept_replacement(seraph::sdk_profile::kInstance, std::string(32, 'b'));
        accept_replacement(seraph::sdk_profile::kInstance, std::string(128, 'b'));
        reject_replacement(seraph::sdk_profile::kInstance, "");
        reject_replacement(seraph::sdk_profile::kInstance, std::string(129, 'b'));
        reject_replacement(seraph::sdk_profile::kPackage, "com.heavenburnsred");
        accept_replacement("6.13.0", "6.12.0");
        accept_replacement("6.13.0", "2027.1-beta+2");
        accept_replacement("4696", "4695");
        accept_replacement("\"metadataVersion\":31", "\"metadataVersion\":32");
        accept_replacement(seraph::sdk_profile::kBuildId, std::string(64, 'b'));
        accept_replacement(seraph::sdk_profile::kIl2cppSha, std::string(64, 'b'));
        accept_replacement(seraph::sdk_profile::kMetadataSha, std::string(64, 'b'));
        reject_replacement("6.13.0", "../client");
        reject_replacement("4696", "0");
        reject_replacement("\"metadataVersion\":31", "\"metadataVersion\":0");
        reject_replacement(seraph::sdk_profile::kBuildId, "odd");
        reject_replacement(seraph::sdk_profile::kIl2cppSha, std::string(63, 'b'));
        reject_replacement(seraph::sdk_profile::kOrigin, "http://127.0.0.1:18443");
        reject_replacement(seraph::sdk_profile::kOrigin, "http://localhost:18767");
        reject_replacement(seraph::sdk_profile::kOrigin, "http://127.0.0.1:18767/");
        accept_replacement(seraph::sdk_profile::kConsumer, "other-local-consumer");
        accept_replacement(seraph::sdk_profile::kConsumer, std::string(128, 'c'));
        reject_replacement(seraph::sdk_profile::kConsumer, "");
        reject_replacement(seraph::sdk_profile::kConsumer, std::string(129, 'c'));
        accept_replacement(seraph::sdk_profile::kConsumer, std::string(127, 'c') + "\\/");
        reject_replacement(seraph::sdk_profile::kConsumer, std::string(128, 'c') + "\\/");
        reject_replacement(seraph::sdk_profile::kConsumer, "consumer\\q");
        reject_replacement(seraph::sdk_profile::kConsumer, "consumer\\n");
        reject_replacement(seraph::sdk_profile::kConsumer, "consumer\\");
        reject_replacement(seraph::sdk_profile::kConsumer, std::string("consumer\n"));
        reject_replacement(std::string(64, 'a'), std::string(63, 'a'));
        reject_replacement(std::string(64, 'a'), std::string(65, 'a'));
        reject_replacement(std::string(64, 'a'), std::string(64, 'A'));
        reject_replacement("\"consumerKey\"", "\"consumerSecret\"");
        reject_replacement("\"versionCode\"", "\"metadataVersion\"");
        require(!seraph::parse_sdk_local_config(valid() + "{}", out));
        require(!seraph::parse_sdk_local_config(valid().substr(0, valid().size() - 1), out));
        require(!seraph::parse_sdk_local_config(valid() + std::string(4096, ' '), out));
        require(!seraph::parse_sdk_local_config(valid() + std::string(1, '\0'), out));
        reject_replacement("seraph-android-test", "seraph\\u002dandroid-test");
        using seraph::valid_sdk_private_metadata;
        require(valid_sdk_private_metadata(true, 10572, 10572, 0600, 1, 703));
        require(!valid_sdk_private_metadata(false, 10572, 10572, 0600, 1, 703));
        require(!valid_sdk_private_metadata(true, 0, 10572, 0600, 1, 703));
        require(!valid_sdk_private_metadata(true, 10572, 10572, 0644, 1, 703));
        require(!valid_sdk_private_metadata(true, 10572, 10572, 0400, 1, 703));
        require(!valid_sdk_private_metadata(true, 10572, 10572, 0660, 1, 703));
        require(!valid_sdk_private_metadata(true, 10572, 10572, 0600, 2, 703));
        require(!valid_sdk_private_metadata(true, 10572, 10572, 0600, 0, 703));
        require(!valid_sdk_private_metadata(true, 10572, 10572, 0600, 1, -1));
        require(!valid_sdk_private_metadata(true, 10572, 10572, 0600, 1, 0));
        require(!valid_sdk_private_metadata(true, 10572, 10572, 0600, 1, 4097));
        std::printf("{\"passed\":true,\"checks\":%u,\"scope\":\"host exact SDK JSON parser only\"}\n", checks);
        return 0;
    } catch (...) { std::puts("{\"passed\":false,\"scope\":\"host parser\"}"); return 1; }
}
