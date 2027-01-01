#include "../src/api_redirect_url.h"
#include "../src/api_url_observation.h"
#include "../src/catalog_resource_url.h"

#include <cstdlib>
#include <iostream>
#include <string>

namespace {
unsigned checks;
void require(bool condition, const char* message) {
    ++checks;
    if (condition) return;
    std::cerr << message << '\n';
    std::exit(1);
}
}

int main() {
    std::string output;
    require(seraph::api_redirect::rewrite_official_url(
        "https://api.heaven-burns-red.wfs.games/api/app/start?x=1&y=two",
        "http://127.0.0.1:18443", output), "global API host was not rewritten");
    require(output == "http://127.0.0.1:18443/api/app/start?x=1&y=two",
        "path or query changed during rewrite");
    require(seraph::api_redirect::rewrite_official_url(
        "https://api-ap.heaven-burns-red.wfs.games/api/user/pull",
        "http://127.0.0.1:18443", output), "regional API host was not rewritten");
    require(output == "http://127.0.0.1:18443/api/user/pull", "regional path changed");
    require(seraph::api_redirect::rewrite_official_url(
        "https://api-kr.heaven-burns-red.wfs.games", "http://127.0.0.1:18443", output),
        "root API URL was not rewritten");
    require(output == "http://127.0.0.1:18443/", "root path is not canonical");
    for (const auto input : {
        "https://api.heaven-burns-red.wfs.games.evil.test/api/app/start",
        "https://api.heaven-burns-red.wfs.games:443/api/app/start",
        "http://api.heaven-burns-red.wfs.games/api/app/start",
        "https://heaven-burns-red-assets.akamaized.net/prod/assets/x",
    }) {
        require(!seraph::api_redirect::rewrite_official_url(input, "http://127.0.0.1:18443", output),
            "unapproved origin was rewritten");
    }
    require(!seraph::api_redirect::rewrite_official_url(
        "https://api.heaven-burns-red.wfs.games/api/x", "http://example.test:18443", output),
        "non-loopback replacement was accepted by the fixed client profile");
    require(seraph::api_redirect::official_android_bundle_url(
        "https://heaven-burns-red-assets.akamaized.net/prod/assets/6.13.0/Android/0123456789abcdef0123456789abcdef.bundle?x=1"),
        "official Android bundle URL was not recognized");
    for (const auto input : {
        "https://heaven-burns-red-assets.akamaized.net:443/prod/assets/6.13.0/Android/0123456789abcdef0123456789abcdef.bundle",
        "https://heaven-burns-red-assets.akamaized.net.evil.test/prod/assets/6.13.0/Android/0123456789abcdef0123456789abcdef.bundle",
        "https://heaven-burns-red-assets.akamaized.net/prod/assets/../Android/0123456789abcdef0123456789abcdef.bundle",
        "https://heaven-burns-red-assets.akamaized.net/prod/assets/6.13.0/Android/0123456789abcdef0123456789abcdeg.bundle",
    }) require(!seraph::api_redirect::official_android_bundle_url(input),
        "unapproved CDN bundle URL was accepted");
    using namespace seraph::api_observation;
    const auto catalog = inspect("https://heaven-burns-red-assets-ap.akamaized.net/prod/catalog_a.hash?token=public-fixture#fragment");
    require(catalog.origin == static_cast<unsigned>(Origin::AssetsAp) &&
        catalog.kind == static_cast<unsigned>(Kind::CatalogHash), "public CDN catalog was misclassified");
    require(catalog.path_fingerprint == fingerprint("/prod/catalog_a.hash") &&
        catalog.authority_fingerprint == fingerprint("heaven-burns-red-assets-ap.akamaized.net"),
        "diagnostic fingerprint included query/fragment or changed the path");
    const auto different_query = inspect("https://heaven-burns-red-assets-ap.akamaized.net/prod/catalog_a.hash?token=different#other");
    require(same(catalog, different_query), "query/fragment values affected diagnostic identity");
    const auto credentials = inspect("https://public-user:public-password@api.heaven-burns-red.wfs.games/api/x");
    require(credentials.origin == static_cast<unsigned>(Origin::MalformedAuthority) &&
        credentials.authority_fingerprint == 0 && credentials.path_fingerprint == 0,
        "credential authority reached diagnostic fingerprints");
    const auto malicious = inspect("https://api.heaven-burns-red.wfs.games.evil.test/catalog.bin");
    require(malicious.origin == static_cast<unsigned>(Origin::OtherHttp), "host suffix gained official diagnostic identity");
    const auto apk = inspect("jar:file:///public-fixture/base.apk!/assets/aa/catalog.bin");
    require(apk.scheme == static_cast<unsigned>(Scheme::JarFile) &&
        apk.kind == static_cast<unsigned>(Kind::CatalogBinary), "APK catalog scheme was not recognized");
    const auto local = inspect("file:///public-fixture/catalog.hash?x=public");
    require(local.origin == static_cast<unsigned>(Origin::File) &&
        local.kind == static_cast<unsigned>(Kind::CatalogHash), "local catalog scheme was not recognized");
    const auto public_file = seraph::api_redirect::kPublicMaintenanceUrl;
    require(seraph::api_redirect::rewrite_public_maintenance_url(std::string(public_file) + "?t=public#fragment",
        seraph::api_redirect::kBootstrapOrigin, output), "fixed public maintenance URL was not rewritten");
    require(output == "http://127.0.0.1:18767/api/android/bootstrap/maintenance?t=public#fragment",
        "maintenance query/fragment changed");
    for (const auto& input : {std::string(public_file) + "/extra", std::string(public_file) + ".evil",
            std::string("https://heaven-burns-red-assets.akamaized.net/prod/assets/x.bundle"),
            std::string("https://heaven-burns-red-assets.akamaized.net:443/prod/maintenance/seq2pxbps5tx9zrx9s59ewe7356izj6g6rnpj7t9")})
        require(!seraph::api_redirect::rewrite_public_maintenance_url(input, seraph::api_redirect::kBootstrapOrigin, output),
            "non-fixed CDN resource was rewritten");
    require(!seraph::api_redirect::rewrite_public_maintenance_url(public_file, "http://example.test:18767", output),
        "unapproved public bootstrap destination was accepted");
    namespace cr = seraph::catalog_resource;
    struct DirectoryMetadata { unsigned owner, group, mode; };
    for (const auto input : {DirectoryMetadata{1000,1000,0775}, DirectoryMetadata{0,1000,0775},
            DirectoryMetadata{0,0,0755}, DirectoryMetadata{1000,2000,0755}})
        require(cr::trusted_directory_metadata(input.owner,input.group,input.mode),
            "system-controlled Android installation directory was rejected");
    for (const auto input : {DirectoryMetadata{10572,1000,0755}, DirectoryMetadata{1000,2000,0775},
            DirectoryMetadata{1000,1000,0777}, DirectoryMetadata{0,0,0777}, DirectoryMetadata{0,2000,02775}})
        require(!cr::trusted_directory_metadata(input.owner,input.group,input.mode),
            "untrusted writer supplied an Android installation directory");
    constexpr auto next_catalog = "d06df18baa6956fa7e660e1919aa7813fefb1239";
    require(cr::rewrite_cdn(std::string(cr::kBinaryUrl) + "?public=1#part", "6.13.10", next_catalog, output) &&
        output == std::string("https://heaven-burns-red-assets.akamaized.net/prod/assets/6.13.10/Android/catalog_") +
            next_catalog + ".bin?public=1#part", "independent resource selection changed program URL rules");
    require(seraph::api_redirect::official_android_bundle_url(
        "https://heaven-burns-red-assets.akamaized.net/prod/assets/6.13.10/Android/0123456789abcdef0123456789abcdef.bundle", "6.13.10"),
        "selected resource bundle version was rejected");
    for (const auto value : {"6.13", "6.13.10.", "6.013.10", "6.13.100000", "2027.1-beta+2", "old.catalog+1"}) {
        require(cr::rewrite_cdn(cr::kHashUrl, value, next_catalog, output),
            "valid independent resource label was rejected");
        const auto bundle = std::string(cr::kOrigin) + value + "/Android/0123456789abcdef0123456789abcdef.bundle";
        require(seraph::api_redirect::official_android_bundle_url(bundle) &&
                seraph::api_redirect::official_android_bundle_url(bundle, value), "actual bundle label was rejected");
    }
    require(!cr::rewrite_cdn(cr::kHashUrl, std::string(65, 'a'), next_catalog, output), "unbounded resource label was accepted");
    for (const auto value : {"", "../assets", "6.13.10/../", "6.13.10?x=1", "6..13", "x\n"}) {
        output = "unchanged";
        require(!cr::rewrite_cdn(cr::kHashUrl, value, next_catalog, output) && output == "unchanged",
            "malformed selected resource version was accepted");
    }
    for (const auto value : {"", "../", "D06df18baa6956fa7e660e1919aa7813fefb1239", "d06df18baa6956fa7e660e1919aa7813fefb1239?"})
        require(!cr::rewrite_cdn(cr::kHashUrl, "6.13.10", value, output), "malformed selected catalog was accepted");
    require(!cr::rewrite_cdn(std::string(cr::kHashUrl) + "/extra", "6.13.10", next_catalog, output),
        "catalog rewrite expanded to non-catalog requests");
    std::string hash_uri, binary_uri;
    require(cr::apk_uri("/data/app/~~public=token/com.heavenburnsred.seraph-public=/split_android_assetpack.apk!/assets/assetpack/aa/catalog.hash",
        cr::Kind::Hash, hash_uri), "installed catalog hash URI was rejected");
    require(hash_uri == "jar:file:///data/app/~~public=token/com.heavenburnsred.seraph-public=/split_android_assetpack.apk!/assets/assetpack/aa/catalog.hash",
        "Android APK path token or fixed ZIP member changed");
    require(cr::apk_uri("/data/app/public/split_android_assetpack.apk!/assets/assetpack/aa/catalog.bin",
        cr::Kind::Binary, binary_uri), "installed catalog binary URI was rejected");
    const std::string installed_root="/data/app/~~public=token/com.heavenburnsred.seraph-public=";
    std::string mapped_root;
    require(cr::installed_apk_root(installed_root+"/split_config.arm64_v8a.apk!/lib/arm64-v8a/libil2cpp.so",mapped_root) &&
        mapped_root==installed_root,"verified mapped clone APK root was rejected");
    for (const auto& bad:{std::string("/data/app/public/com.heavenburnsred-public/split_config.arm64_v8a.apk!/lib/arm64-v8a/libil2cpp.so"),
            installed_root+"/split_config.arm64_v8a.apk!/lib/x86/libil2cpp.so",std::string("/data/user/0/com.heavenburnsred.seraph/files/libil2cpp.so")})
        require(!cr::installed_apk_root(bad,mapped_root),"unrelated module supplied a catalog root");
    std::string source_apk;
    require(cr::installed_request(hash_uri,installed_root,&source_apk).kind==cr::Kind::Hash &&
        source_apk==installed_root+"/split_android_assetpack.apk","installed catalog source identity was lost");
    const auto selected_uri=std::string(cr::kOrigin)+"previous_release_2/Android/catalog_"+next_catalog;
    for (const auto suffix:{"","?public=1#part"}) {
        require(cr::rewrite_installed_cdn(hash_uri+suffix,installed_root,"previous_release_2",next_catalog,output) &&
            output==selected_uri+".hash"+suffix,"startup jar hash did not follow the signed selection");
        std::string selected_binary;
        require(cr::apk_uri(installed_root+"/split_android_assetpack.apk!/assets/assetpack/aa/catalog.bin",cr::Kind::Binary,selected_binary) &&
            cr::rewrite_installed_cdn(selected_binary+suffix,installed_root,"previous_release_2",next_catalog,output) &&
            output==selected_uri+".bin"+suffix,"startup jar binary did not follow the signed selection");
    }
    for (const auto& bad:{hash_uri+"/extra",hash_uri+"?x=\n",std::string("jar:file:///data/app/public/official.apk!/assets/assetpack/aa/catalog.hash"),
            std::string("jar:file://")+installed_root+"-other/split_android_assetpack.apk!/assets/assetpack/aa/catalog.hash",
            std::string("jar:file://")+installed_root+"/../official.apk!/assets/assetpack/aa/catalog.hash",
            std::string("jar:file://")+installed_root+"/split_android_assetpack.apk!/assets/assetpack/aa/settings.json"}) {
        output="unchanged";require(!cr::rewrite_installed_cdn(bad,installed_root,"6.13.10",next_catalog,output) && output=="unchanged",
            "startup catalog rewrite escaped the mapped clone or member boundary");
    }
    for (const auto suffix : {"", "?t=public", "#fragment", "?t=public#fragment"}) {
        require(cr::rewrite(std::string(cr::kHashUrl) + suffix, hash_uri, binary_uri, output) && output == hash_uri,
            "fixed hash request did not preserve the installed destination");
        require(cr::rewrite(std::string(cr::kBinaryUrl) + suffix, hash_uri, binary_uri, output) && output == binary_uri,
            "fixed binary request did not preserve the installed destination");
    }
    for (const auto& input : {std::string(cr::kHashUrl) + ".evil", std::string(cr::kHashUrl) + "/extra",
            std::string(cr::kHashUrl) + "?x=public\n", std::string(cr::kHashUrl) + "?x=public\x7f",
            std::string("https://heaven-burns-red-assets.akamaized.net:443/prod/assets/6.13.0/Android/catalog_ac88a6545d2eddd59f2bab758b4f9f6c15f99903.hash"),
            std::string("https://heaven-burns-red-assets-ap.akamaized.net/prod/assets/6.13.0/Android/catalog_ac88a6545d2eddd59f2bab758b4f9f6c15f99903.hash"),
            std::string("https://heaven-burns-red-assets.akamaized.net.evil.test/prod/assets/6.13.0/Android/catalog_ac88a6545d2eddd59f2bab758b4f9f6c15f99903.hash"),
            std::string("https://heaven-burns-red-assets.akamaized.net/prod/assets/../Android/catalog_ac88a6545d2eddd59f2bab758b4f9f6c15f99903.hash"),
            std::string("https://heaven-burns-red-assets.akamaized.net/prod/assets/6.13.0/Android/00000000000000000000000000000000.bundle")}) {
        output = "unchanged";
        require(!cr::rewrite(input, hash_uri, binary_uri, output) && output == "unchanged",
            "non-fixed asset request was rewritten");
    }
    const auto actual_catalog = std::string(cr::kOrigin) + "2028.2-beta+1/Android/catalog_" + std::string(40, 'a') + ".hash?public=1#part";
    require(cr::request_kind(actual_catalog) == cr::Kind::Hash &&
        cr::rewrite_cdn(actual_catalog, "old.catalog+1", next_catalog, output) &&
        output == std::string(cr::kOrigin) + "old.catalog+1/Android/catalog_" + next_catalog + ".hash?public=1#part",
        "actual source catalog was bound to the compiled program");
    require(cr::rewrite(actual_catalog, hash_uri, binary_uri, output) && output == hash_uri,
        "actual source catalog could not use a verified installed member");
    for (const auto& bad : {std::string(cr::kOrigin) + "2028/Android/catalog_" + std::string(39, 'a') + ".hash",
                          std::string(cr::kOrigin) + "2028/Android/catalog_" + std::string(40, 'A') + ".hash"})
        require(cr::request_kind(bad) == cr::Kind::None, "malformed actual catalog identity was accepted");
    for (const auto target : {"", "http://127.0.0.1:18443/catalog.hash",
            "file:///data/app/public/assetpack.apk!/assets/assetpack/aa/catalog.hash",
            "jar:file:///data/app/../official/assetpack.apk!/assets/assetpack/aa/catalog.hash",
            "jar:file:///data/app/%2E%2E/official/assetpack.apk!/assets/assetpack/aa/catalog.hash",
            "jar:file:///data/app//public/assetpack.apk!/assets/assetpack/aa/catalog.hash",
            "jar:file:///data/app/public%2Fother/assetpack.apk!/assets/assetpack/aa/catalog.hash",
            "jar:file:///data/app/public%3Dtoken/assetpack.apk!/assets/assetpack/aa/catalog.hash",
            "jar:file:///data/app/public/assetpack.apk!/assets/assetpack/aa/catalog.bin",
            "jar:file:///data/app/public/assetpack.apk!/assets/assetpack/aa/catalog.hash?x=public",
            "jar:file:///data/app/public/assetpack.apk!/assets/other/catalog.hash",
            "jar:file:///storage/emulated/0/Android/data/com.heavenburnsred/files/base.apk!/assets/assetpack/aa/catalog.hash"}) {
        output = "unchanged";
        require(!cr::rewrite(cr::kHashUrl, target, binary_uri, output) && output == "unchanged",
            "unqualified or altered catalog destination was accepted");
    }
    for (const auto origin : {"/data/app/public/assetpack.apk!/assets/other/catalog.hash",
            "/data/app/public/assetpack.apk!/assets/assetpack/aa/catalog.hash!/extra",
            "/data/app/../official/assetpack.apk!/assets/assetpack/aa/catalog.hash",
            "/data/app/public/assetpack.apk?x=public!/assets/assetpack/aa/catalog.hash",
            "/data/app/public/assetpack.apk\n!/assets/assetpack/aa/catalog.hash"})
        require(!cr::apk_uri(origin, cr::Kind::Hash, output), "invalid installed origin was accepted");
    require(!cr::rewrite(cr::kHashUrl, binary_uri, hash_uri, output), "catalog member kind was interchangeable");
    std::cout << "{\"passed\":true,\"checks\":" << checks << ",\"scope\":\"actual resource URL rewrite, verified installed catalog URI, and query-free diagnostic boundaries\"}\n";
    return 0;
}
