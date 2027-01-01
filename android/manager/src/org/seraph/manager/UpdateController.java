package org.seraph.manager;

import android.app.PendingIntent;
import android.content.Context;
import android.content.Intent;
import android.content.pm.PackageInfo;
import android.content.pm.PackageInstaller;
import android.net.Uri;
import android.os.Build;
import java.io.File;
import java.io.FileOutputStream;
import java.io.InputStream;
import java.io.OutputStream;
import java.io.RandomAccessFile;
import java.nio.channels.FileLock;
import java.nio.charset.StandardCharsets;
import org.json.JSONObject;
import org.seraph.offline.updates.UpdateContract;

/** Persistent install/finalize state; resource and SDK publication follows actual successful installation. */
final class UpdateController {
    static final String INSTALL_ACTION = "org.seraph.manager.CLIENT_INSTALL_RESULT";
    final Context context;
    final UpdateRegistry registry;
    final UpdateStorage storage;
    final RootUpdateFiles files;
    private final File preparedFile, pendingFile, statusFile;
    UpdateController(Context context) throws Exception {
        this.context = context.getApplicationContext(); registry = new UpdateRegistry(this.context); storage = new UpdateStorage(this.context);
        files = new RootUpdateFiles(this.context); preparedFile = new File(storage.root, "prepared.json");
        pendingFile = new File(storage.root, "pending.json"); statusFile = new File(storage.root, "status.json");
    }
    private static final class Lock implements AutoCloseable {
        final RandomAccessFile file; final FileLock lock;
        Lock(File root) throws Exception {
            file = new RandomAccessFile(new File(root, "controller.lock"), "rw"); android.system.Os.chmod(new File(root, "controller.lock").getPath(), 0600);
            FileLock acquired;
            try {acquired=file.getChannel().tryLock();UpdateContract.require(acquired!=null,"update_controller_busy");}
            catch(Exception error){file.close();throw error;}
            lock=acquired;
        }
        @Override public void close() throws Exception { lock.release(); file.close(); }
    }
    JSONObject pending() throws Exception { return pendingFile.exists() ? UpdateStorage.json(pendingFile, 65536) : null; }
    JSONObject prepared() throws Exception { return preparedFile.exists() ? UpdateStorage.json(preparedFile, 4096) : null; }
    JSONObject status() throws Exception { return statusFile.exists() ? UpdateStorage.json(statusFile, 8192) : null; }
    private void status(String state, String message) throws Exception {
        UpdateStorage.writeJson(statusFile, new JSONObject().put("schemaVersion", 1).put("state", state).put("message", message)
                .put("updatedAt", System.currentTimeMillis()));
    }
    private String postSync(JSONObject pending, File stage, InstalledClient installed) throws Exception {
        JSONObject result=new MasterSync(context,pending,stage,new MasterSync.Journal(){
            @Override public void save(JSONObject value) throws Exception {UpdateStorage.writeJson(pendingFile,value);}
            @Override public void update(String state,String message) throws Exception {status(state,message);}
        }).finish(installed);
        String prefix=pending.optBoolean("clientUnchanged")?"共存客户端已与官服同步。\n":pending.optString("kind").equals("master-only")?"":"客户端 / 资源更新已提交。\n";
        String message=prefix+result.getString("message");
        if(result.optBoolean("ok")){UpdateContract.require(pendingFile.delete(),"update_pending_cleanup_failed");UpdateStorage.syncDirectory(storage.root);}
        UpdateStorage.writeJson(statusFile,new JSONObject().put("schemaVersion",1).put("state",result.optBoolean("ok")?"complete":"partial-failure")
                .put("message",message).put("result",result).put("updatedAt",System.currentTimeMillis()));
        return message;
    }
    void prepareMasterOnly() throws Exception {
        try(Lock lock=new Lock(storage.root)) {
            UpdateContract.require(pending()==null,"finish_pending_update_before_master_sync");InstalledClient client=InstalledClient.read(context,registry,true);
            UpdateContract.require(client!=null&&client.supportsResources(),"master_sync_client_required");files.requireStopped(client);File stage=storage.newStage();
            UpdateStorage.writeJson(pendingFile,new JSONObject().put("schemaVersion",1).put("kind","master-only").put("stage",stage.getName())
                    .put("state","post-sync").put("clientCommitted",true).put("syncMaster",true).put("sourceFingerprint",UpdateRegistry.fingerprint(client.program)));
            status("post-sync","正在同步官服 master，完成后自动启动私服并报告健康检查结果。");
        }
    }
    String check() throws Exception {
        StringBuilder text = new StringBuilder(); InstalledClient client = InstalledClient.read(context, registry, true);
        if (client == null) text.append("共存客户端：尚未安装\n");
        else {
            text.append("共存客户端：").append(client.info.versionName).append(" / ").append(UpdateRegistry.code(client.info)).append('\n');
            RootUpdateFiles.Pointer pointer = files.read(client, registry, false);
            text.append("资源：").append(pointer.selection == null ? client.program.getString("builtinResourceVersion") : pointer.selection.getString("resourceVersion"))
                    .append(pointer.selection == null ? "（客户端内置）\n" : "（已选择签名资源目录）\n");
            if (!client.supportsResources()) text.append("此客户端需先安装支持更新协议的版本，才能独立切换资源。\n");
            try { RootUpdateFiles.Pointer previous = files.read(client, registry, true);
                text.append("资源回滚：可用\n"); }
            catch (Exception absent) { if (!"resource_rollback_unavailable".equals(absent.getMessage())) throw absent; }
        }
        try {
            PackageInfo source = context.getPackageManager().getPackageInfo("com.heavenburnsred", 0);
            text.append("官服客户端：").append(source.versionName).append(" / ").append(UpdateRegistry.code(source)).append('\n');
            text.append("可从本机官服提取完整安装包，按实际程序结构生成共存客户端。\n");
        } catch (android.content.pm.PackageManager.NameNotFoundException absent) { text.append("官服客户端：尚未安装\n"); }
        text.append(new ClientSigningKey(context).ready() ? "本机签名身份：已设置\n" : "本机签名身份：首次同步前需导入现有客户端签名\n");
        JSONObject prepared = prepared(); if (prepared != null) text.append("已验证更新包：").append(prepared.getString("description")).append('\n');
        JSONObject pending = pending(); if (pending != null) text.append("上次更新：").append(pending.getString("state")).append("，可继续处理。\n");
        File master=new File(context.getFilesDir(),"seraph-server/instance/master-sync.json");
        if(master.exists()) {JSONObject value=UpdateStorage.json(master,4*1024*1024);text.append("已部署官服 master：").append(value.getJSONObject("catalog").getString("version"))
                .append("，").append(value.getInt("tableCount")).append(" 表已验证（").append(value.getInt("jsonTableCount")).append(" 个 JSON 表）。\n");}
        return text.toString();
    }
    private JSONObject target(UpdateContract.Bundle bundle) throws Exception {
        if (!bundle.hasProgram()) return null;
        JSONObject header = bundle.manifest.getJSONObject("program");
        return UpdateRegistry.describe(header.getString("profileId"), header.getJSONObject("fingerprint"));
    }
    private void preflight(UpdateContract.Bundle bundle) throws Exception {
        target(bundle); InstalledClient installed = InstalledClient.read(context, registry, true);
        if (installed == null) UpdateContract.require(bundle.hasProgram(), "resource_update_requires_installed_client");
        else {
            files.read(installed, registry, false);
            if (!bundle.hasProgram()) UpdateContract.require(installed.supportsResources(), "resource_update_client_protocol_required");
        }
    }
    boolean prepareOfficial() throws Exception {
        try (Lock lock = new Lock(storage.root)) {
            UpdateContract.require(pending() == null, "finish_pending_update_before_local_sync");
            PackageInfo source = LocalClientSync.official(context);
            InstalledClient installed = InstalledClient.read(context, registry, true);
            if (installed != null) {
                files.requireStopped(installed);
            }
            UpdateContract.require(new ClientSigningKey(context).ready(), "client_signing_key_setup_required");
            File work = new File(storage.root, "local-work.json");
            if (work.exists()) {
                JSONObject stale = UpdateStorage.json(work, 4096), prepared = prepared();
                if (prepared == null || !prepared.getString("stage").equals(stale.getString("stage"))) {
                    File old = new File(storage.root, stale.getString("stage")); if (old.exists()) storage.discard(storage.stage(stale.getString("stage")));
                }
                UpdateContract.require(work.delete(), "local_work_cleanup");
            }
            File stage = storage.newStage(); boolean published = false;
            UpdateStorage.writeJson(work, new JSONObject().put("schemaVersion", 1).put("stage", stage.getName()));
            try {
                new LocalClientSync(context, registry).prepare(stage, message -> status("local-preparing", message));
                UpdateContract.Bundle bundle = UpdateContract.inspect(new File(stage, "bundle.zip"), registry.signer);
                preflight(bundle); storage.verifyExtracted(stage, bundle); InstalledClient.validateApks(context, registry, stage, bundle);
                boolean unchanged=installed != null && installed.matches(bundle);
                JSONObject previous = prepared();
                UpdateStorage.writeJson(preparedFile, new JSONObject().put("schemaVersion", 1).put("stage", stage.getName()).put("bundleId", bundle.id)
                        .put("description", description(bundle)).put("source", "installed-official")); published = true;
                if (previous != null && !previous.getString("stage").equals(stage.getName())) storage.discard(storage.stage(previous.getString("stage")));
                if(unchanged) {
                    UpdateStorage.writeJson(pendingFile,new JSONObject().put("schemaVersion",1).put("stage",stage.getName()).put("bundleId",bundle.id)
                            .put("state","post-sync").put("clientCommitted",true).put("clientUnchanged",true).put("syncMaster",true).put("sessionId",-1));
                    status("post-sync","共存客户端已与本机官服同步，继续同步 master 并自动启动私服……");return false;
                }
                status("verified", "已从本机官服生成并验证完整共存客户端：" + description(bundle)); return true;
            } finally {
                if (!published) storage.discard(stage);
                if (work.exists()) UpdateContract.require(work.delete(), "local_work_cleanup");
            }
        }
    }
    String importBundle(Uri uri) throws Exception {
        try (Lock lock = new Lock(storage.root)) {
            UpdateContract.require(pending() == null, "finish_pending_update_before_import"); File stage = storage.newStage();
            boolean published = false;
            try {
            File bundleFile = new File(stage, "bundle.zip");
            try (InputStream input = context.getContentResolver().openInputStream(uri); FileOutputStream output = new FileOutputStream(bundleFile)) {
                UpdateContract.require(input != null, "update_document_unavailable"); byte[] block = new byte[131072]; int count; long total = 0;
                while ((count = input.read(block)) != -1) {
                    total += count; UpdateContract.require(total <= UpdateContract.MAX_TOTAL + 32L * 1024 * 1024, "update_archive_size"); output.write(block, 0, count);
                }
                output.getFD().sync();
            }
            android.system.Os.chmod(bundleFile.getPath(), 0600);
            UpdateContract.Bundle bundle = UpdateContract.inspect(bundleFile, registry.signer); preflight(bundle);
            storage.extract(stage, bundle); if (bundle.hasProgram()) InstalledClient.validateApks(context, registry, stage, bundle);
            String description = description(bundle);
            JSONObject oldPrepared = prepared();
            UpdateStorage.writeJson(preparedFile, new JSONObject().put("schemaVersion", 1).put("stage", stage.getName()).put("bundleId", bundle.id)
                    .put("description", description));
            published = true;
            if (oldPrepared != null && !oldPrepared.getString("stage").equals(stage.getName())) {
                try { storage.discard(storage.stage(oldPrepared.getString("stage"))); }
                catch (Exception cleanup) { android.util.Log.w("SeraphUpdate", "Previous staging cleanup requires attention: " + cleanup.getMessage()); }
            }
            status("verified", "签名、全部载荷哈希及程序 / 资源边界已通过：" + description); return description;
            } catch (Exception error) {
                if (!published) try { storage.discard(stage); } catch (Exception cleanup) { error.addSuppressed(cleanup); }
                throw error;
            }
        }
    }
    static String description(UpdateContract.Bundle bundle) throws Exception {
        String program = bundle.hasProgram() ? "客户端 " + bundle.manifest.getJSONObject("program").getJSONObject("fingerprint").getString("versionName") : "";
        String resource = bundle.hasResources() ? "资源 " + bundle.selection.getString("resourceVersion") : "";
        return program + (!program.isEmpty() && !resource.isEmpty() ? " + " : "") + resource + "（" + bundle.entries.size() + " 个文件）";
    }
    private UpdateContract.Bundle load(File stage, String id) throws Exception {
        UpdateContract.Bundle bundle = UpdateContract.inspect(new File(stage, "bundle.zip"), registry.signer);
        UpdateContract.require(bundle.id.equals(id), "prepared_bundle_changed"); target(bundle); storage.verifyExtracted(stage, bundle); return bundle;
    }
    String apply() throws Exception {
        try (Lock lock = new Lock(storage.root)) {
            UpdateContract.require(pending() == null, "update_pending_use_resume"); JSONObject prepared = prepared();
            UpdateContract.require(prepared != null, "import_and_verify_update_first"); File stage = storage.stage(prepared.getString("stage"));
            UpdateContract.Bundle bundle = load(stage, prepared.getString("bundleId")); preflight(bundle);
            InstalledClient installed = InstalledClient.read(context, registry, true);
            if (installed != null) files.requireStopped(installed);
            JSONObject pending = new JSONObject().put("schemaVersion", 1).put("stage", stage.getName()).put("bundleId", bundle.id)
                    .put("state", bundle.hasProgram() ? "installing" : "finalizing").put("sessionId", -1).put("restartService", false)
                    .put("syncMaster","installed-official".equals(prepared.optString("source")));
            if (bundle.hasProgram()) {
                InstalledClient.validateApks(context, registry, stage, bundle);
                if (Build.VERSION.SDK_INT >= 26) UpdateContract.require(context.getPackageManager().canRequestPackageInstalls(), "allow_manager_install_source_in_settings");
                boolean restart = SdkConfigs.willChange(context, target(bundle));
                if (restart) { new RootResourceBroker(context).stopOwned(); pending.put("restartService", true); }
                PackageInstaller installer = context.getPackageManager().getPackageInstaller();
                PackageInstaller.SessionParams params = new PackageInstaller.SessionParams(PackageInstaller.SessionParams.MODE_FULL_INSTALL);
                params.setAppPackageName(UpdateContract.PACKAGE); long total = 0;
                for (UpdateContract.Entry entry : bundle.entries) if (entry.path.startsWith("apks/")) total += entry.bytes;
                params.setSize(total); int id = installer.createSession(params); pending.put("sessionId", id);
                try { UpdateStorage.writeJson(pendingFile, pending); }
                catch (Exception error) { installer.abandonSession(id); throw error; }
                boolean commitAttempted = false;
                try (PackageInstaller.Session session = installer.openSession(id)) {
                    if (installed != null) files.beginClientInstall(installed, stage, bundle);
                    for (UpdateContract.Entry entry : bundle.entries) if (entry.path.startsWith("apks/")) {
                        try (InputStream input = new java.io.FileInputStream(new File(stage, entry.path)); OutputStream output = session.openWrite(entry.path.substring(5), 0, entry.bytes)) {
                            byte[] block = new byte[131072]; int count; while ((count = input.read(block)) != -1) output.write(block, 0, count); session.fsync(output);
                        }
                    }
                    Intent result = new Intent(context, UpdateInstallReceiver.class).setAction(INSTALL_ACTION).putExtra("seraphSession", id);
                    int flags = PendingIntent.FLAG_UPDATE_CURRENT | (Build.VERSION.SDK_INT >= 31 ? PendingIntent.FLAG_MUTABLE : 0);
                    PendingIntent sender = PendingIntent.getBroadcast(context, id, result, flags);
                    commitAttempted = true;
                    session.commit(sender.getIntentSender());
                } catch (Exception error) {
                    // A binder/close failure can arrive after the platform accepted commit.
                    // Retain the marker and pending identity until resume checks actual APKs.
                    if (commitAttempted) {
                        status("install-required", "系统安装结果需继续确认；请继续完成上次更新。");
                    } else {
                        installer.abandonSession(id);
                        if (installed != null) files.finishClientInstall(installed, bundle);
                        UpdateContract.require(pendingFile.delete(), "update_pending_cleanup_failed");
                    }
                    throw error;
                }
                status("installing", "已提交系统安装；安装确认通过后再提交资源和 SDK 配置。"); return "请完成 Android 的客户端安装确认。";
            }
            UpdateStorage.writeJson(pendingFile, pending); status("finalizing", "正在提交已验证资源，下次启动游戏生效。");
            return "已准备资源提交，可在此页面查看完成状态。";
        }
    }
    String applyRoot() throws Exception {
        try (Lock lock = new Lock(storage.root)) {
            UpdateContract.require(pending() == null, "update_pending_use_resume"); JSONObject prepared = prepared();
            UpdateContract.require(prepared != null, "import_and_verify_update_first"); File stage = storage.stage(prepared.getString("stage"));
            UpdateContract.Bundle bundle = load(stage, prepared.getString("bundleId"));
            UpdateContract.require(bundle.hasProgram(), "root_install_client_bundle_required"); preflight(bundle);
            InstalledClient installed = InstalledClient.read(context, registry, true); if (installed != null) files.requireStopped(installed);
            InstalledClient.validateApks(context, registry, stage, bundle);
            boolean restart = SdkConfigs.willChange(context, target(bundle));
            RootClientInstaller installer = new RootClientInstaller(context); int id = installer.create(bundle);
            JSONObject pending = new JSONObject().put("schemaVersion", 1).put("stage", stage.getName()).put("bundleId", bundle.id)
                    .put("state", "root-installing").put("installer", "root").put("sessionId", id).put("restartService", restart)
                    .put("syncMaster","installed-official".equals(prepared.optString("source"))).put("serviceStopped",!restart);
            try { UpdateStorage.writeJson(pendingFile, pending); }
            catch (Exception error) { installer.abandon(id); throw error; }
            try {
                if(restart) {new RootResourceBroker(context).stopOwned();pending.put("serviceStopped",true);UpdateStorage.writeJson(pendingFile,pending);}
                if (installed != null) files.beginClientInstall(installed, stage, bundle);
                installer.writeAndCommit(id, stage, bundle); pending.put("state", "finalizing"); UpdateStorage.writeJson(pendingFile, pending);
            } catch (Exception error) {
                // A lost Root result can follow a successful platform commit. Keep
                // the session and staging identity so resume checks actual APKs.
                status("install-required", "Root 安装结果需继续确认；请继续完成上次更新，或取消仍在等待的安装。"); throw error;
            }
            status("finalizing", "Root 系统安装已完成，正在校验实际 APK 并提交资源和 SDK 配置。");
            return "Root 系统安装已完成，已准备后续校验与提交。";
        }
    }
    private String finalizeUpdate(JSONObject pending, File stage, UpdateContract.Bundle bundle) throws Exception {
        InstalledClient installed = InstalledClient.read(context, registry, true);
        UpdateContract.require(installed != null && installed.supportsResources(), "installed_update_protocol_required");
        if (bundle.hasProgram()) UpdateContract.require(installed.matches(bundle) && UpdateContract.sameFingerprint(
                UpdateRegistry.fingerprint(installed.program), bundle.manifest.getJSONObject("program").getJSONObject("fingerprint")),
                "installed_complete_apk_set_hash_mismatch");
        if(!pending.optBoolean("clientCommitted")) {
        files.requireStopped(installed);
        if (bundle.hasProgram()) files.selectProgramBuiltin(installed, registry, stage);
        if (bundle.hasResources()) files.publish(installed, registry, stage, bundle);
        if (bundle.hasProgram()) {
            File config = SdkConfigs.synchronize(context, installed.program); if (config != null) files.publishSdk(installed, config);
            files.finishClientInstall(installed, bundle);
        }
        pending.put("clientCommitted",true).put("state","post-sync");UpdateStorage.writeJson(pendingFile,pending);
        }
        return postSync(pending,stage,installed);
    }
    boolean installResult(Intent intent) throws Exception {
        try (Lock lock = new Lock(storage.root)) {
            JSONObject pending = pending(); if (pending == null) return false;
            int id = intent.getIntExtra("seraphSession", -2);
            if (id != pending.getInt("sessionId") || id != intent.getIntExtra(PackageInstaller.EXTRA_SESSION_ID, id)) return false;
            int result = intent.getIntExtra(PackageInstaller.EXTRA_STATUS, PackageInstaller.STATUS_FAILURE);
            if (result == PackageInstaller.STATUS_PENDING_USER_ACTION) {
                Intent confirmation = intent.getParcelableExtra(Intent.EXTRA_INTENT); UpdateContract.require(confirmation != null, "installer_confirmation_missing");
                pending.put("state", "confirming").put("confirmation", confirmation.toUri(0)); UpdateStorage.writeJson(pendingFile, pending);
                status("confirming", "等待 Android 系统安装确认；可在更新页面继续。"); return false;
            }
            if (result != PackageInstaller.STATUS_SUCCESS) {
                File stage = storage.stage(pending.getString("stage")); UpdateContract.Bundle bundle = load(stage, pending.getString("bundleId"));
                InstalledClient installed = InstalledClient.read(context, registry, true);
                if (installed != null && installed.matches(bundle)) {
                    pending.put("state", "finalizing").remove("confirmation"); UpdateStorage.writeJson(pendingFile, pending); return true;
                }
                if (installed != null) files.finishClientInstall(installed, bundle);
                status("failed", "系统安装未成功（状态 " + result + "），资源指针与 SDK 配置未提交。可重新应用已验证更新包。");
                pendingFile.delete(); return false;
            }
            pending.put("state", "finalizing").remove("confirmation"); UpdateStorage.writeJson(pendingFile, pending);
            status("finalizing", "系统安装已成功，正在校验实际 APK 并提交资源和 SDK 配置。"); return true;
        }
    }
    void reportFailure(Exception error) throws Exception {
        if(error instanceof java.nio.channels.OverlappingFileLockException||"update_controller_busy".equals(error.getMessage()))return;
        String reason = error.getMessage() == null ? error.getClass().getSimpleName() : error.getMessage();
        String message = reason.contains("client_signing_key_setup_required") ? "首次同步前，请导入现有客户端签名身份。" :
                reason.contains("sdk_rsa_generator") || reason.contains("sdk_product_branch") ? "官服 SDK 的实际方法结构已改变，需要更新相应转换规则。" :
                reason.contains("clone_is_running") ? "共存游戏仍在运行。请正常退出游戏后再同步。" : "更新未完成：" + reason;
        boolean pending = pending() != null;
        status(pending ? "finalize-required" : "failed", message + (pending ? " 可点击“从官服同步共存客户端”继续处理。" : ""));
    }
    String resume() throws Exception {
        try (Lock lock = new Lock(storage.root)) {
            JSONObject pending = pending(); UpdateContract.require(pending != null, "no_pending_update");
            if("master-only".equals(pending.optString("kind"))) {
                InstalledClient installed=InstalledClient.read(context,registry,true);UpdateContract.require(installed!=null&&installed.supportsResources()&&
                        UpdateContract.sameFingerprint(UpdateRegistry.fingerprint(installed.program),pending.getJSONObject("sourceFingerprint")),"master_sync_installed_client_changed");
                return postSync(pending,storage.stage(pending.getString("stage")),installed);
            }
            File stage = storage.stage(pending.getString("stage")); UpdateContract.Bundle bundle = load(stage, pending.getString("bundleId"));
            if (!pending.optBoolean("clientCommitted") && !pending.getString("state").equals("finalizing")) {
                InstalledClient installed = InstalledClient.read(context, registry, true);
                if (installed != null && installed.matches(bundle) && pending.optString("installer").equals("root")) {
                    RootClientInstaller installer = new RootClientInstaller(context); int id = pending.getInt("sessionId");
                    if (installer.active(id) && !installer.sealed(id)) installer.abandon(id);
                }
                if (installed == null || !installed.matches(bundle)) {
                if (pending.optString("installer").equals("root")) {
                    RootClientInstaller installer = new RootClientInstaller(context); int id = pending.getInt("sessionId");
                    if (installer.active(id)) {
                        if (installer.sealed(id)) return "Root 系统安装仍在处理，可稍后继续或取消等待中的安装。";
                        if(pending.optBoolean("restartService")&&!pending.optBoolean("serviceStopped")) {new RootResourceBroker(context).stopOwned();pending.put("serviceStopped",true);UpdateStorage.writeJson(pendingFile,pending);}
                        if (installed != null) files.beginClientInstall(installed, stage, bundle);
                        installer.writeAndCommit(id, stage, bundle);
                        installed = InstalledClient.read(context, registry, true);
                    }
                } else {
                    PackageInstaller.SessionInfo session = context.getPackageManager().getPackageInstaller().getSessionInfo(pending.getInt("sessionId"));
                    if (session != null) return "系统安装仍在处理；请完成确认，或取消等待中的安装。";
                }
                if (installed == null || !installed.matches(bundle)) {
                    if (installed != null) files.finishClientInstall(installed, bundle);
                    pendingFile.delete(); status("failed", "未发现完整目标 APK 集；资源与 SDK 配置未提交，可重新应用。"); return "上次客户端安装未完成，可重新应用已验证更新包。";
                }
                }
                pending.put("state", "finalizing"); UpdateStorage.writeJson(pendingFile, pending);
            }
            return finalizeUpdate(pending, stage, bundle);
        }
    }
    String cancelInstall() throws Exception {
        try (Lock lock = new Lock(storage.root)) {
            JSONObject pending = pending(); UpdateContract.require(pending != null && !pending.optBoolean("clientCommitted") && !pending.getString("state").equals("finalizing"),
                    "finalization_must_resume");
            File stage = storage.stage(pending.getString("stage")); UpdateContract.Bundle bundle = load(stage, pending.getString("bundleId"));
            InstalledClient installed = InstalledClient.read(context, registry, true);
            UpdateContract.require(installed == null || !installed.matches(bundle), "installed_client_must_finalize");
            if (pending.optString("installer").equals("root")) new RootClientInstaller(context).abandon(pending.getInt("sessionId"));
            else context.getPackageManager().getPackageInstaller().abandonSession(pending.getInt("sessionId"));
            if (installed != null) files.finishClientInstall(installed, bundle);
            pendingFile.delete(); status("cancelled", "已取消等待中的客户端安装，资源与 SDK 配置未提交。"); return "已取消等待中的安装。";
        }
    }
    String rollback() throws Exception {
        try (Lock lock = new Lock(storage.root)) {
            UpdateContract.require(pending() == null, "finish_pending_update_before_rollback"); InstalledClient installed = InstalledClient.read(context, registry, true);
            UpdateContract.require(installed != null && installed.supportsResources(), "resource_rollback_client_required");
            File stage = storage.newStage(); try { files.rollback(installed, registry, stage); } finally { storage.discard(stage); }
            status("rolled-back", "已切换到上一资源目录，现有缓存保留。下次启动游戏生效。");
            return "已回滚到上一资源目录。";
        }
    }
    String clearPrepared() throws Exception {
        try (Lock lock = new Lock(storage.root)) {
            UpdateContract.require(pending() == null, "finish_pending_update_before_cleanup");
            if (preparedFile.exists()) UpdateContract.require(preparedFile.delete(), "update_prepared_cleanup");
            File[] children = storage.root.listFiles(); UpdateContract.require(children != null, "update_cleanup_list");
            for (File child : children) if (child.getName().matches("stage-[a-f0-9-]{36}")) storage.discard(child);
            status("cleaned", "已清理管理器本地更新包；已安装客户端、资源目录和游戏缓存保留。"); return "本地更新包已清理。";
        }
    }
}
