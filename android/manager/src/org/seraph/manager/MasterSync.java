package org.seraph.manager;

import android.content.Context;
import android.content.pm.PackageInfo;
import android.net.ConnectivityManager;
import android.net.LinkProperties;
import android.net.Network;
import android.os.SystemClock;
import android.system.Os;
import android.system.StructStat;
import java.io.File;
import java.net.InetAddress;
import java.nio.charset.StandardCharsets;
import java.security.MessageDigest;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.List;
import java.util.UUID;
import java.util.concurrent.TimeUnit;
import java.util.regex.Matcher;
import java.util.regex.Pattern;
import org.json.JSONArray;
import org.json.JSONObject;
import org.seraph.offline.updates.ProgramIdentity;
import org.seraph.offline.updates.UpdateContract;

/** Public master fetch, recoverable publication, explicit START and live readiness. */
final class MasterSync {
    interface Journal { void save(JSONObject pending) throws Exception; void update(String state, String message) throws Exception; }
    interface Lifecycle { JSONObject execute(String action) throws Exception; JSONObject healthy(JSONObject master) throws Exception; }
    private final Context context;
    private final JSONObject pending;
    private final File stage, work, candidate, instance, current, backup, resultFile;
    private final Journal journal;
    private final Lifecycle service;
    private final MasterResourceSync resources;
    private static final Pattern MASTER = Pattern.compile("Master[A-Za-z0-9_]+\\.(json|bin)");
    private static final String TYPES = ".save-sync-master-types";
    private static final int MAX_TYPES = 2*1024*1024;
    MasterSync(Context context, JSONObject pending, File stage, Journal journal) throws Exception {
        this(context,pending,stage,journal,new ServiceCommands(context));
    }
    MasterSync(Context context, JSONObject pending, File stage, Journal journal, Lifecycle service) throws Exception {
        this.context=context; this.pending=pending; this.stage=stage; this.journal=journal; this.service=service;
        if (!pending.has("masterOperationId")) { pending.put("masterOperationId", UUID.randomUUID().toString()); journal.save(pending); }
        String id=pending.getString("masterOperationId"); UpdateContract.require(id.matches("[a-f0-9-]{36}"),"master_operation_identity");
        work=new File(stage,"master-work"); UpdateStorage.directory(work); candidate=new File(work,"candidate");
        instance=new File(context.getFilesDir().getCanonicalFile(),"seraph-server/instance"); current=new File(instance,"master");
        backup=new File(instance,"master-previous-"+id); resultFile=new File(work,"result.json");
        resources=new MasterResourceSync(context,pending,stage,work,journal);
    }
    private void phase(String phase, String message) throws Exception {
        pending.put("state","post-sync").put("masterPhase",phase); journal.save(pending); journal.update("post-sync",message);
    }
    private JSONObject inputs(InstalledClient installed) throws Exception {
        PackageInfo official=LocalClientSync.official(context); List<File> paths=LocalClientSync.paths(official);
        File seed=new File(stage,"official-inputs.json"); JSONObject value;
        if (seed.exists()) value=UpdateStorage.json(seed,65536);
        else {
            File copies=new File(work,"official-apks");
            if(copies.exists()) {
                UpdateStorage.directory(copies);File[] unfinished=copies.listFiles();UpdateContract.require(unfinished!=null,"master_unfinished_apk_list");
                for(File file:unfinished) {
                    android.system.StructStat state=Os.lstat(file.getPath());
                    UpdateContract.require(file.getName().matches("(?:base|split_[A-Za-z0-9_.-]+)\\.apk")&&android.system.OsConstants.S_ISREG(state.st_mode)&&
                            state.st_uid==android.os.Process.myUid()&&state.st_nlink==1&&(state.st_mode&0777)==0600,"master_unfinished_apk_boundary");
                    UpdateContract.require(file.delete(),"master_unfinished_apk_cleanup");
                }
            }
            List<File> readable=new ArrayList<>(); LocalClientSync sync=new LocalClientSync(context,new UpdateRegistry(context));
            JSONArray apks=new JSONArray(), sourcePaths=new JSONArray();
            for (File path:paths) { File file=sync.readable(path,work); readable.add(file); apks.put(new JSONObject().put("path",file.getPath()).put("sha256",UpdateStorage.hash(file))); sourcePaths.put(path.getPath()); }
            value=new JSONObject().put("schemaVersion",1).put("versionName",official.versionName).put("versionCode",UpdateRegistry.code(official))
                    .put("sourcePaths",sourcePaths).put("apks",apks).put("fingerprint",ProgramIdentity.inspect(readable,official.versionName,UpdateRegistry.code(official)))
                    .put("catalog",ProgramIdentity.catalog(readable)); UpdateStorage.writeJson(seed,value);
        }
        requireCurrentSource(value);
        UpdateContract.require(UpdateContract.sameFingerprint(value.getJSONObject("fingerprint"),UpdateRegistry.fingerprint(installed.program)),"master_official_client_program_mismatch");
        return value;
    }
    private void requireCurrentSource(JSONObject seed) throws Exception {
        PackageInfo official=LocalClientSync.official(context); List<File> paths=LocalClientSync.paths(official);
        JSONArray expected=seed.getJSONArray("sourcePaths");
        UpdateContract.require(seed.optInt("schemaVersion")==1 && official.versionName.equals(seed.getString("versionName")) &&
                UpdateRegistry.code(official)==seed.getLong("versionCode") && paths.size()==expected.length(),"master_official_install_changed");
        for (int i=0;i<paths.size();i++) UpdateContract.require(paths.get(i).getPath().equals(expected.getString(i)),"master_official_install_changed");
    }
    private JSONArray catalogs() throws Exception {
        File destination=new File(work,"official-catalogs"); UpdateStorage.directory(destination);
        File[] old=destination.listFiles(); UpdateContract.require(old!=null,"master_catalog_list");
        for (File file:old) { UpdateContract.require(file.getName().matches("catalog_[a-f0-9]{40}\\.(bin|hash)"),"master_catalog_copy_name"); UpdateStorage.hash(file); UpdateContract.require(file.delete(),"master_catalog_capture_cleanup"); }
        PackageInfo official=LocalClientSync.official(context); int user=android.os.Process.myUid()/100000,uid=android.os.Process.myUid();
        String external="/storage/emulated/"+user+"/Android/data/com.heavenburnsred/files/com.unity.addressables";
        String privatePath=official.applicationInfo.dataDir;
        UpdateContract.require(privatePath.equals("/data/user/"+user+"/com.heavenburnsred") || user==0&&privatePath.equals("/data/data/com.heavenburnsred"),"master_official_data_root");
        StringBuilder script=new StringBuilder("set -eu\n[ \"$(id -u)\" = 0 ] || exit 91\numask 077\ncount=0\ndst=").append(RootUpdateFiles.quote(destination.getPath())).append("\n")
                .append("[ -d \"$dst\" ] && [ ! -L \"$dst\" ] && [ \"$(stat -c '%u:%a' \"$dst\")\" = '").append(uid).append(":700' ] || exit 92\n");
        for (String source:new String[]{external,privatePath+"/files/com.unity.addressables"}) {
            script.append("dir=").append(RootUpdateFiles.quote(source)).append("\nif [ -d \"$dir\" ]; then\n[ ! -L \"$dir\" ] || exit 93\n")
                    .append("for src in \"$dir\"/catalog_*.bin; do\n[ -e \"$src\" ] || continue\nname=${src##*/}\n")
                    .append("printf '%s' \"$name\" | grep -Eq '^catalog_[a-f0-9]{40}\\.bin$' || continue\nhash=${src%.bin}.hash\n")
                    .append("[ -f \"$src\" ] && [ ! -L \"$src\" ] && [ -f \"$hash\" ] && [ ! -L \"$hash\" ] || exit 94\n")
                    .append("size=$(stat -c '%s' \"$src\"); hsize=$(stat -c '%s' \"$hash\")\n[ \"$size\" -ge 32 ] && [ \"$size\" -le 67108864 ] && [ \"$hsize\" -gt 0 ] && [ \"$hsize\" -le 128 ] || exit 95\n")
                    .append("before=$(stat -c '%d:%i:%s:%Y' \"$src\"); hbefore=$(stat -c '%d:%i:%s:%Y' \"$hash\")\n")
                    .append("if [ -e \"$dst/$name\" ]; then [ \"$(sha256sum \"$src\" | cut -d ' ' -f 1)\" = \"$(sha256sum \"$dst/$name\" | cut -d ' ' -f 1)\" ] && [ \"$(sha256sum \"$hash\" | cut -d ' ' -f 1)\" = \"$(sha256sum \"$dst/${name%.bin}.hash\" | cut -d ' ' -f 1)\" ] || exit 96; continue; fi\n")
                    .append("count=$((count+1)); [ \"$count\" -le 16 ] || exit 97\ncp \"$src\" \"$dst/$name\"; cp \"$hash\" \"$dst/${name%.bin}.hash\"\n")
                    .append("chown ").append(uid).append(":").append(uid).append(" \"$dst/$name\" \"$dst/${name%.bin}.hash\"; chmod 600 \"$dst/$name\" \"$dst/${name%.bin}.hash\"; restorecon -F \"$dst/$name\" \"$dst/${name%.bin}.hash\"\n")
                    .append("[ \"$before\" = \"$(stat -c '%d:%i:%s:%Y' \"$src\")\" ] && [ \"$hbefore\" = \"$(stat -c '%d:%i:%s:%Y' \"$hash\")\" ] || exit 98\ndone\nfi\n");
        }
        script.append("echo master_catalogs_copied\n");
        UpdateContract.require(catalogCaptureAcknowledged(new RootResourceBroker(context).root(script.toString(),90000L)),"master_catalog_capture_unconfirmed");
        JSONArray result=new JSONArray(); File[] files=destination.listFiles(); UpdateContract.require(files!=null,"master_catalog_list"); Arrays.sort(files);
        for (File file:files) if(file.getName().endsWith(".bin")) result.put(new JSONObject().put("id",file.getName().substring(8,48))
                .put("path",file.getPath()).put("hashPath",new File(destination,file.getName().replace(".bin",".hash")).getPath()));
        return result;
    }
    static boolean catalogCaptureAcknowledged(String output) {
        if(output==null)return false;String value=output.trim();
        // Root already verified the exit code; restorecon may prepend SELinux diagnostics.
        return "master_catalogs_copied".equals(value.substring(value.lastIndexOf('\n')+1).trim());
    }
    private File executable() throws Exception {
        File binary=new File(context.getApplicationInfo().nativeLibraryDir,"libseraph-master-android-arm64.so");
        UpdateContract.require(binary.isFile()&&binary.canExecute(),"master_decoder_not_packaged");
        JSONObject backend; try(java.io.InputStream input=context.getAssets().open("backend-build.json")) { backend=new JSONObject(new String(UpdateContract.read(input,65536),StandardCharsets.UTF_8)); }
        UpdateContract.require(UpdateStorage.hash(binary).equals(backend.getJSONObject("artifacts").getJSONObject("seraph-master-android-arm64").getString("sha256")),"master_decoder_identity");
        return binary;
    }
    private void normalizeDecoderFile(File file) throws Exception {
        if (!file.exists()) return;
        StructStat state = Os.lstat(file.getPath());
        UpdateContract.require(android.system.OsConstants.S_ISREG(state.st_mode) && state.st_uid == android.os.Process.myUid() &&
                state.st_nlink == 1 && file.getAbsoluteFile().equals(file.getCanonicalFile()), "master_decoder_output_boundary");
        Os.chmod(file.getPath(), 0600);
    }
    private void tool(String... arguments) throws Exception {
        List<String> command=new ArrayList<>(); command.add(executable().getPath()); command.addAll(Arrays.asList(arguments));
        if(arguments.length>0&&"verify".equals(arguments[0])) {command.add("--lock");command.add(new File(stage.getParentFile(),"master-cache").getPath());}
        Process process=new ProcessBuilder(command).redirectErrorStream(true).start(); java.io.ByteArrayOutputStream output=new java.io.ByteArrayOutputStream();
        Thread reader=new Thread(()-> {try(java.io.InputStream input=process.getInputStream()){byte[] block=new byte[4096];int n;while((n=input.read(block))!=-1) if(output.size()<65536)output.write(block,0,Math.min(n,65536-output.size()));}catch(Exception ignored){}} ,"SeraphMasterOutput"); reader.setDaemon(true);reader.start();
        long deadline=SystemClock.elapsedRealtime()+2100000L; String shown="";
        try {
            while(!process.waitFor(750L,TimeUnit.MILLISECONDS)) {
                if(SystemClock.elapsedRealtime()>deadline) throw new java.io.IOException("master_decoder_timeout");
                File progress=new File(work,"progress.json"); normalizeDecoderFile(progress); if(progress.isFile()) { JSONObject value=UpdateStorage.json(progress,8192);
                    if(pending.getString("masterOperationId").equals(value.optString("operationId"))&&!shown.equals(value.optString("message"))) {
                        shown=value.optString("message"); journal.update("master-sync",shown);
                    }
                }
            }
            reader.join(5000L); UpdateContract.require(!reader.isAlive(),"master_decoder_output_unclosed");
            normalizeDecoderFile(new File(work,"progress.json")); normalizeDecoderFile(resultFile);
            if(process.exitValue()!=0) {String reason=new String(output.toByteArray(),StandardCharsets.UTF_8).trim();if(reason.length()>512)reason=reason.substring(reason.length()-512);throw new java.io.IOException("master_decoder_failed:"+reason);}
        } finally {if(process.isAlive())process.destroyForcibly();}
    }
    private JSONObject fetch(InstalledClient installed) throws Exception {
        JSONObject seed=inputs(installed), fingerprint=seed.getJSONObject("fingerprint"), catalog=seed.getJSONObject("catalog");
        JSONArray dns=dnsServers(); UpdateContract.require(dns.length()>0,"master_network_dns_unavailable");
        File cache=new File(stage.getParentFile(),"master-cache"); UpdateStorage.directory(cache); UpdateStorage.clearDirectory(candidate);
        JSONObject request=new JSONObject().put("schemaVersion",1).put("operationId",pending.getString("masterOperationId"))
                .put("apks",seed.getJSONArray("apks")).put("catalogs",catalogs()).put("builtinVersion",catalog.getString("resourceVersion"))
                .put("builtinCatalogId",catalog.getString("assetHash")).put("dnsServers",dns).put("il2cppSha256",fingerprint.getString("il2cppSha256"))
                .put("metadataSha256",fingerprint.getString("metadataSha256")).put("output",candidate.getPath()).put("cache",cache.getPath())
                .put("progress",new File(work,"progress.json").getPath());
        File requestFile=new File(work,"request.json"); UpdateStorage.writeJson(requestFile,request);
        phase("fetching","正在从官服公开 CDN 同步和校验最新 master 数据……");
        tool("fetch","--request",requestFile.getPath(),"--output",resultFile.getPath()); requireCurrentSource(seed);
        JSONObject result=readResult(installed); tool("verify","--input",resultFile.getPath(),"--output",candidate.getPath());
        phase("verified","官服 master 已全部验证，正在准备私服切换……");return result;
    }
    private JSONArray dnsServers() {
        JSONArray result=new JSONArray();
        ConnectivityManager connectivity=(ConnectivityManager)context.getSystemService(Context.CONNECTIVITY_SERVICE);
        if(connectivity==null)return result;
        Network network=connectivity.getActiveNetwork(); LinkProperties properties=network==null?null:connectivity.getLinkProperties(network);
        if(properties==null)return result;
        for(InetAddress address:properties.getDnsServers()) {
            String value=address.getHostAddress();
            if(value!=null&&!value.isEmpty()&&!address.isAnyLocalAddress()&&!address.isMulticastAddress())result.put(value);
        }
        return result;
    }
    private JSONObject readResult(InstalledClient installed) throws Exception {
        JSONObject value=UpdateStorage.json(resultFile,4*1024*1024);
        UpdateContract.require(value.optInt("schemaVersion")==1&&"seraph-android-master-sync".equals(value.optString("kind"))&&value.optBoolean("complete")&&
                pending.getString("masterOperationId").equals(value.getString("operationId"))&&
                UpdateRegistry.fingerprint(installed.program).getString("il2cppSha256").equals(value.getString("il2cppSha256"))&&
                UpdateRegistry.fingerprint(installed.program).getString("metadataSha256").equals(value.getString("metadataSha256"))&&
                UpdateContract.hex(value.getString("masterSha256"),64)&&UpdateContract.hex(value.getString("fileListSha256"),64),"master_result_identity");
        JSONObject catalog=value.getJSONObject("catalog"); UpdateContract.require(UpdateContract.version(catalog.getString("version"))&&
                UpdateContract.hex(catalog.getString("id"),40)&&UpdateContract.hex(catalog.getString("md5"),32)&&
                UpdateContract.hex(catalog.getString("sha256"),64),"master_catalog_result_identity");
        typesBytes(value);
        return value;
    }
    private static void validateTypes(byte[] raw, JSONObject hashes, String metadata) throws Exception {
        UpdateContract.require(raw.length>0&&raw.length<=MAX_TYPES,"master_types_size");
        JSONObject proof=new JSONObject(new String(raw,StandardCharsets.UTF_8));String kind=proof.getString("sourceKind");
        UpdateContract.require("lilypad-master-types/1".equals(proof.getString("format"))&&
                ("dump-cs".equals(kind)||"il2cpp-metadata".equals(kind))&&UpdateContract.hex(proof.getString("sourceSha256"),64)&&
                proof.getJSONObject("schema").getJSONObject("classes").length()>0,"master_types_identity");
        if(!metadata.isEmpty())UpdateContract.require("il2cpp-metadata".equals(kind)&&metadata.equals(proof.getString("sourceSha256")),"master_types_source");
        JSONObject bound=proof.getJSONObject("files");UpdateContract.require(bound.length()==hashes.length()&&hashes.length()>0,"master_types_coverage");
        java.util.Iterator<String> names=hashes.keys();while(names.hasNext()){String name=names.next();
            UpdateContract.require(hashes.getString(name).equals(bound.optString(name)),"master_types_file_binding");}
    }
    private static byte[] typesBytes(JSONObject result) throws Exception {
        String json=result.optString("masterTypesJson",""),digest=result.optString("masterTypesSha256","");
        if(json.isEmpty()&&digest.isEmpty())return null;
        byte[] raw=json.getBytes(StandardCharsets.UTF_8);
        UpdateContract.require(raw.length<=MAX_TYPES&&UpdateContract.hex(digest,64)&&
                digest.equals(UpdateContract.hexBytes(MessageDigest.getInstance("SHA-256").digest(raw))),"master_types_digest");
        JSONObject hashes=new JSONObject();JSONArray files=result.getJSONArray("files");
        for(int i=0;i<files.length();i++){JSONObject file=files.getJSONObject(i);String name=file.getString("name");
            if(name.endsWith(".json")){UpdateContract.require(!hashes.has(name),"master_types_duplicate_table");hashes.put(name,file.getString("sha256"));}}
        validateTypes(raw,hashes,result.getString("metadataSha256"));return raw;
    }
    static JSONObject signature(File master) throws Exception {
        File[] files=master.listFiles();UpdateContract.require(files!=null,"master_existing_list");Arrays.sort(files);StringBuilder list=new StringBuilder(),all=new StringBuilder();int count=0,payloadCount=0;JSONObject hashes=new JSONObject();File types=null;
        for(File file:files) {if(TYPES.equals(file.getName())){types=file;continue;}UpdateContract.require(MASTER.matcher(file.getName()).matches()&&file.isFile(),"master_existing_entry");String digest=UpdateStorage.hash(file);String line=file.getName()+":"+digest+"\n";all.append(line);payloadCount++;if(file.getName().endsWith(".json")){list.append(line);hashes.put(file.getName(),digest);count++;}}
        String typesSHA="";if(types!=null){byte[] raw=UpdateStorage.read(types,MAX_TYPES);validateTypes(raw,hashes,"");typesSHA=UpdateContract.hexBytes(MessageDigest.getInstance("SHA-256").digest(raw));}
        return new JSONObject().put("masterSha256",UpdateContract.hexBytes(MessageDigest.getInstance("SHA-256").digest(list.toString().getBytes(StandardCharsets.UTF_8))))
                .put("jsonTableCount",count).put("fileCount",payloadCount).put("masterTypesSha256",typesSHA).put("fileListSha256",UpdateContract.hexBytes(MessageDigest.getInstance("SHA-256").digest(all.toString().getBytes(StandardCharsets.UTF_8))));
    }
    private boolean sameFiles(JSONObject result) throws Exception {
        if(!current.isDirectory())return false;typesBytes(result);JSONObject actual=signature(current);
        if(actual.getInt("fileCount")!=result.getJSONArray("files").length()||!actual.optString("masterTypesSha256","").equals(result.optString("masterTypesSha256","")))return false;
        JSONArray expected=result.getJSONArray("files");for(int i=0;i<expected.length();i++){JSONObject entry=expected.getJSONObject(i);File file=new File(current,entry.getString("name"));
            if(!file.isFile()||file.length()!=entry.getLong("bytes")||!UpdateStorage.hash(file).equals(entry.getString("sha256")))return false;}
        return true;
    }
    static byte[] assetConfig(byte[] original, JSONObject result) throws Exception {
        String text=new String(original,StandardCharsets.UTF_8); Matcher section=Pattern.compile("(?m)^asset:[ \\t]*\\r?$").matcher(text);
        UpdateContract.require(section.find(),"master_asset_config_section_missing");int start=section.end();UpdateContract.require(!section.find(),"master_asset_config_section_duplicate");
        Matcher next=Pattern.compile("(?m)^[A-Za-z_][A-Za-z0-9_]*:").matcher(text);next.region(start,text.length());int end=next.find()?next.start():text.length();
        String block=text.substring(start,end), version=result.getJSONObject("catalog").getString("version"),hash=result.getJSONObject("catalog").getString("id");
        UpdateContract.require(UpdateContract.version(version)&&UpdateContract.hex(hash,40),"master_asset_config_values");
        for(String key:new String[]{"version","hash"}) { Matcher field=Pattern.compile("(?m)^  "+key+":[^\\r\\n]*").matcher(block);
            UpdateContract.require(field.find(),"master_asset_config_field_missing");int begin=field.start(),finish=field.end();UpdateContract.require(!field.find(),"master_asset_config_field_duplicate");
            block=block.substring(0,begin)+"  "+key+": \""+(key.equals("version")?version:hash)+"\""+block.substring(finish);
        }
        return (text.substring(0,start)+block+text.substring(end)).getBytes(StandardCharsets.UTF_8);
    }
    private File config(){return new File(instance,"lilypad/config.android-test.yaml");}
    private File marker(){return new File(instance,"instance.json");}
    private File receipt(){return new File(instance,"master-sync.json");}
    private void snapshot() throws Exception {
        if(pending.optBoolean("masterSnapshot"))return;
        UpdateStorage.directory(instance);UpdateStorage.directory(current);JSONObject before=signature(current);
        UpdateStorage.write(new File(work,"old-config.yaml"),UpdateStorage.read(config(),65536));
        UpdateStorage.write(new File(work,"old-instance.json"),UpdateStorage.read(marker(),65536));
        boolean hadReceipt=receipt().exists();UpdateStorage.write(new File(work,"old-receipt.json"),hadReceipt?UpdateStorage.read(receipt(),4*1024*1024):"{}\n".getBytes(StandardCharsets.UTF_8));
        pending.put("masterSnapshot",true).put("masterHadReceipt",hadReceipt).put("rollbackMaster",before);journal.save(pending);
    }
    private void promote(JSONObject result) throws Exception {
        snapshot();phase("promoting","正在原子切换已验证 master，并保留上一目录……");
        if(current.exists()&&candidate.exists()) {
            UpdateContract.require(!backup.exists(),"master_promotion_ambiguous_directories");Os.rename(current.getPath(),backup.getPath());UpdateStorage.syncDirectory(instance);
        }
        if(!current.exists()) {
            UpdateContract.require(backup.isDirectory()&&candidate.isDirectory(),"master_promotion_recovery_missing");
            Os.rename(candidate.getPath(),current.getPath());UpdateStorage.syncDirectory(instance);UpdateStorage.syncDirectory(work);
        }
        UpdateContract.require(backup.isDirectory()&&!candidate.exists(),"master_promotion_unconfirmed");
        tool("verify","--input",resultFile.getPath(),"--output",current.getPath());
        byte[] types=typesBytes(result);if(types!=null){UpdateStorage.write(new File(current,TYPES),types);tool("verify","--input",resultFile.getPath(),"--output",current.getPath());}
        byte[] yaml=assetConfig(UpdateStorage.read(new File(work,"old-config.yaml"),65536),result);UpdateStorage.write(config(),yaml);
        JSONObject marker=UpdateStorage.json(new File(work,"old-instance.json"),65536);JSONObject catalog=result.getJSONObject("catalog");
        marker.put("assetVersion",catalog.getString("version")).put("assetHash",catalog.getString("id")).put("masterFiles",result.getInt("jsonTableCount"))
                .put("masterSha256",result.getString("masterSha256")).put("masterCatalogSha256",catalog.getString("sha256"));UpdateStorage.writeJson(marker(),marker);
        UpdateStorage.writeJson(receipt(),result);pending.put("masterPublished",true).put("masterConfigSha256",UpdateStorage.hash(config()))
                .put("masterMarkerSha256",UpdateStorage.hash(marker())).put("masterChanged",true);phase("promoted","master 已切换，正在自动启动私服……");
    }
    private JSONObject rollback(boolean launch, InstalledClient installed) throws Exception {
        phase("rolling-back","master / 客户端资源同步未完成，正在恢复本次切换前的状态……");
        service.execute(NativeServerService.ACTION_STOP);
        JSONObject clientResources=resources.rollback(installed);
        boolean serverSnapshot=pending.optBoolean("masterSnapshot")||backup.exists();
        if(serverSnapshot) {
        if(pending.has("masterConfigSha256"))UpdateContract.require(UpdateStorage.hash(config()).equals(pending.getString("masterConfigSha256"))||
                UpdateStorage.hash(config()).equals(UpdateStorage.hash(new File(work,"old-config.yaml"))),"master_rollback_config_changed");
        if(pending.has("masterMarkerSha256"))UpdateContract.require(UpdateStorage.hash(marker()).equals(pending.getString("masterMarkerSha256"))||
                UpdateStorage.hash(marker()).equals(UpdateStorage.hash(new File(work,"old-instance.json"))),"master_rollback_marker_changed");
        if(backup.exists()) {
            if(current.exists()) {UpdateContract.require(!candidate.exists(),"master_rollback_candidate_collision");Os.rename(current.getPath(),candidate.getPath());UpdateStorage.syncDirectory(instance);UpdateStorage.syncDirectory(work);}
            Os.rename(backup.getPath(),current.getPath());UpdateStorage.syncDirectory(instance);
        } else {JSONObject restored=signature(current),expected=pending.getJSONObject("rollbackMaster");UpdateContract.require(
                restored.getString("fileListSha256").equals(expected.getString("fileListSha256"))&&restored.getInt("fileCount")==expected.getInt("fileCount")&&
                restored.optString("masterTypesSha256","").equals(expected.optString("masterTypesSha256","")),"master_rollback_backup_missing");}
        UpdateStorage.write(config(),UpdateStorage.read(new File(work,"old-config.yaml"),65536));UpdateStorage.write(marker(),UpdateStorage.read(new File(work,"old-instance.json"),65536));
        if(pending.optBoolean("masterHadReceipt"))UpdateStorage.write(receipt(),UpdateStorage.read(new File(work,"old-receipt.json"),4*1024*1024));
        else if(receipt().exists())UpdateContract.require(receipt().delete(),"master_rollback_receipt_cleanup");
        }
        pending.put("masterPublished",false).put("masterSnapshot",false).remove("masterConfigSha256");pending.remove("masterMarkerSha256");
        resources.clearJournal();
        phase("fetching","本次 master / 客户端资源切换已恢复；可继续同步重试。账号、存档和数据库保留。");
        JSONObject report=new JSONObject().put("restored",true).put("masterRestored",serverSnapshot).put("clientResources",clientResources).put("databaseRestored",false);
        if(launch){service.execute(NativeServerService.ACTION_START);report.put("service",service.healthy(signature(current)));}
        return report;
    }
    JSONObject finish(InstalledClient installed) throws Exception {
        JSONObject result=null, health=null, clientResources=null; boolean sync=pending.optBoolean("syncMaster");
        try {
            if(sync)new RootUpdateFiles(context).requireStopped(installed);
            if(sync&&pending.optString("masterPhase").equals("rolling-back")) {rollback(true,installed);}
            if(sync&&(pending.optBoolean("masterPublished")||pending.optString("masterPhase").equals("promoting"))) {
                result=readResult(installed);if(!pending.optBoolean("masterPublished"))promote(result);
                else {tool("verify","--input",resultFile.getPath(),"--output",current.getPath());UpdateContract.require(
                        signature(current).optString("masterTypesSha256","").equals(result.optString("masterTypesSha256","")),"master_published_types_changed");}
            }
            phase(pending.optString("masterPhase","preparing"),"正在准备本地服务文件，保留实例、账号与存档……");
            service.execute(NativeServerService.ACTION_PREPARE);
            if(sync) {
                if(result==null) {
                    if((pending.optString("masterPhase").equals("verified")||resources.hasJournal())&&resultFile.exists()) {result=readResult(installed);tool("verify","--input",resultFile.getPath(),"--output",candidate.getPath());}
                    else result=fetch(installed);
                    new RootUpdateFiles(context).requireStopped(installed); requireCurrentSource(UpdateStorage.json(new File(stage,"official-inputs.json"),65536));
                    resources.prepare(installed,result);
                    boolean changed=!sameFiles(result)||!Arrays.equals(UpdateStorage.read(config(),65536),assetConfig(UpdateStorage.read(config(),65536),result));
                    if(changed) {phase("stopping","官服 master 已验证，正在停止并确认本地服务退出……");service.execute(NativeServerService.ACTION_STOP);promote(result);}
                    else {pending.put("masterChanged",false);UpdateStorage.writeJson(receipt(),result);journal.save(pending);}
                } else {requireCurrentSource(UpdateStorage.json(new File(stage,"official-inputs.json"),65536));resources.prepare(installed,result);}
                phase("publishing-resources","正在提交与私服 master 一致的签名客户端资源目录……");
                clientResources=resources.publish(installed,result);
            }
            phase("starting","正在自动启动私服，等待本次启动命令和实时健康检查……");
            JSONObject command=service.execute(NativeServerService.ACTION_START);health=service.healthy(result);
            JSONObject report=new JSONObject().put("schemaVersion",1).put("ok",true).put("service",health).put("startCommandId",command.getString("commandId"));
            String message="私服已自动启动，并通过当前命令确认与连续实时健康检查。";
            if(result!=null) {
                JSONObject catalog=result.getJSONObject("catalog");JSONArray legacy=result.getJSONArray("legacyRetainedTables");
                report.put("master",new JSONObject().put("version",catalog.getString("version")).put("catalogId",catalog.getString("id"))
                        .put("catalogMd5",catalog.getString("md5")).put("catalogSha256",catalog.getString("sha256")).put("masterSha256",result.getString("masterSha256")).put("tableCount",result.getInt("tableCount"))
                        .put("jsonTableCount",result.getInt("jsonTableCount")).put("legacyRetainedTables",legacy).put("checkedAt",result.getLong("checkedAt")));
                report.put("clientResources",clientResources);
                message="官服 master "+catalog.getString("version")+" 已同步："+result.getInt("tableCount")+" / "+result.getInt("tableCount")+" 表验证通过，"+
                        result.getInt("jsonTableCount")+" 个 JSON 表已由私服实际加载。"+(legacy.length()>0?legacy.length()+" 个旧格式表保留已解密二进制。":"")+
                        "\n共存客户端已选择同一资源目录："+catalog.getString("id")+"，签名和完整目录校验通过；下次启动生效。\n"+message;
            }
            phase("healthy",message);return report.put("message",message);
        } catch(Exception failure) {
            String reason=failure.getMessage()==null?failure.getClass().getSimpleName():failure.getMessage();if(reason.length()>1024)reason=reason.substring(0,1024);
            JSONObject report=new JSONObject().put("schemaVersion",1).put("ok",false).put("error",reason);String recovery="";
            boolean interrupted=Thread.currentThread().isInterrupted()||reason.contains("native_command_superseded");
            try {
                if(pending.optBoolean("masterPublished")||backup.exists()||pending.optString("masterPhase").equals("promoting")||resources.hasJournal()) {
                    JSONObject restored=rollback(!interrupted,installed);report.put("rollback",restored);recovery=restored.has("service")?"本次 master / 资源切换已恢复，私服已重新启动并通过健康检查。":"本次 master / 资源切换已恢复，服务保持停止。";
                } else if(!interrupted) {service.execute(NativeServerService.ACTION_START);health=service.healthy(current.isDirectory()?signature(current):null);report.put("service",health);recovery="现有 master 保留，私服已启动并通过健康检查。";}
            } catch(Exception recoveryFailure) {report.put("recoveryError",recoveryFailure.getMessage());recovery="服务恢复未确认成功，请查看失败原因并继续重试。";}
            String message="同步未完成："+reason+"\n"+recovery+"\n可点击“继续完成上次更新”重试；账号、存档和数据库保留。";
            UpdateStorage.writeJson(new File(work,"failure.json"),report);pending.put("lastPostSyncError",reason);journal.save(pending);return report.put("message",message);
        }
    }
}
