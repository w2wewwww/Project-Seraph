package org.seraph.manager;
import android.content.Context;
import java.io.File;
import java.io.InputStream;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.util.Base64;
import org.json.JSONObject;
import org.seraph.offline.updates.UpdateContract;

/** Root-private checkpoints are never packaged with credentials or account data. */
final class RepairArchive {
 private RepairArchive() {}
 private static JSONObject identity(Context context) throws Exception {
  byte[] raw;try(InputStream in=context.getAssets().open("repair/identity.json")){raw=UpdateContract.read(in,16384);}
  UpdateContract.require(UpdateContract.sha256(raw).equals(ManagerBuildInfo.REPAIR_IDENTITY_SHA),"repair_identity_hash");
  JSONObject i=new JSONObject(new String(raw,StandardCharsets.UTF_8));ClientTemplate template=new ClientTemplate(context);
  UpdateContract.require(i.getInt("schemaVersion")==1 && i.getString("kitVersion").equals("2026.12.30-r1") && template.identity.equals(i.getString("clientTemplateSha256")),"repair_template_identity");
  UpdateContract.require(UpdateContract.sha256(Base64.getDecoder().decode(template.profile.getString("gameServerPublicKeyPkcs1Base64"))).equals(i.getString("publicKeySha256")),"repair_public_key_identity");
  UpdateContract.require(UpdateContract.sha256(template.payload("libseraph_bootstrap.so")).equals(i.getString("bootstrapSha256")) && UpdateContract.sha256(template.payload("libshadowhook.so")).equals(i.getString("shadowhookSha256")),"repair_native_template_identity");
  JSONObject backend;try(InputStream in=context.getAssets().open("backend-build.json")){backend=new JSONObject(new String(UpdateContract.read(in,65536),StandardCharsets.UTF_8));}
  UpdateContract.require(backend.getJSONObject("artifacts").getJSONObject("seraph-admin-android-arm64").getString("sha256").equals(i.getString("gatewaySha256")),"repair_gateway_identity");
  return i;
 }
 private static String quote(String s){return "'"+s.replace("'","'\\''")+"'";}
 private static void invoke(Context context,String action) throws IOException {invoke(context,action,"");}
 private static void invoke(Context context,String action,String commandId) throws IOException {
  try {
   JSONObject i=identity(context);File helper=new File(context.getApplicationInfo().nativeLibraryDir,"libseraph-repair-vault.so");
   UpdateContract.require(helper.isFile()&&helper.canExecute()&&UpdateStorage.hash(helper).equals(i.getString("repairHelperSha256")),"repair_helper_identity");
   int uid=android.os.Process.myUid();int client=-1;try{client=context.getPackageManager().getApplicationInfo("com.heavenburnsred.seraph",0).uid;}catch(android.content.pm.PackageManager.NameNotFoundException absent){}
   UpdateContract.require(uid>=10000&&uid<100000&&client<100000,"repair_user_scope");
   String app="/data/user/0/org.seraph.manager/files";String server=app+"/seraph-server";
   String script="set -eu\n[ \"$(id -u)\" = 0 ] || exit 91\n"+
    "control=/data/adb/seraph/native-host/control.lockfile\n[ -f \"$control\" ] && [ ! -L \"$control\" ] && [ \"$(stat -c '%u:%g:%a' \"$control\")\" = '0:0:600' ] || { echo repair_host_control_missing; exit 92; }\n"+
    "exec 9>>\"$control\"\ntries=0; while ! flock -n 9 9>&9; do tries=$((tries+1)); [ \"$tries\" -lt 30 ] || { echo repair_host_control_busy; exit 93; }; sleep 1; done\n";
   if(action.equals("stop-checkpoint"))script+=
    "if ! /system/bin/sh /data/adb/modules/seraph_native_host/host.sh /data/adb/modules/seraph_native_host /data/adb/seraph/native-host --verify-stopped >/dev/null 2>&1; then\n"+
    "state=/data/adb/seraph/native-host; [ ! -e \"$state/request\" ] && [ ! -L \"$state/request\" ] || { echo repair_pending_host_request; exit 94; };\n"+
    "request_id=\"$(date +%s)$$\"; tmp=\"$state/request-$request_id.repair\"; (umask 077; printf '%s|stop\\n' \"$request_id\" > \"$tmp\"); chmod 600 \"$tmp\"; mv \"$tmp\" \"$state/request\";\n"+
    "tries=0; while :; do response=$(cat \"$state/response\" 2>/dev/null || true); if [ \"$(printf '%s' \"$response\" | cut -d '|' -f 1)\" = \"$request_id\" ]; then [ \"$(printf '%s' \"$response\" | cut -d '|' -f 2)\" = stopped ] || exit 95; break; fi; tries=$((tries+1)); [ \"$tries\" -lt 100 ] || { echo repair_stop_unconfirmed; exit 96; }; /system/bin/toybox sleep 1; done\nfi\n";
   if(action.equals("checkpoint")||action.equals("stop-checkpoint"))script+="/system/bin/sh /data/adb/modules/seraph_native_host/host.sh /data/adb/modules/seraph_native_host /data/adb/seraph/native-host --verify-stopped >/dev/null\n";
   // Clearing manager data can leave independently hosted services alive.
   // Stop only ownership-verified native services before restoring an absent DB.
   if(action.equals("restore"))script+="if [ ! -f "+quote(server+"/pg/data/PG_VERSION")+" ]; then\n"+
    "/system/bin/sh /data/adb/modules/seraph_native_host/host.sh /data/adb/modules/seraph_native_host /data/adb/seraph/native-host --stop-once >/dev/null\n"+
    "/system/bin/sh /data/adb/modules/seraph_native_host/host.sh /data/adb/modules/seraph_native_host /data/adb/seraph/native-host --verify-stopped >/dev/null\nfi\n";
   if(action.equals("start")) {
    File serverRoot=new File(context.getFilesDir().getCanonicalFile(),"seraph-server");
    JSONObject resource=new JSONObject().put("socket_name","@seraph.resources.v1").put("allowed_uid",client)
     .put("source_files_root","/storage/emulated/0/Android/data/com.heavenburnsred/files").put("max_clients",8).put("request_timeout_ms",3000);
    UpdateStorage.writeJson(new File(serverRoot,"instance/private/resource-broker.json"),resource);
    JSONObject backend;try(InputStream in=context.getAssets().open("backend-build.json")){backend=new JSONObject(new String(UpdateContract.read(in,65536),StandardCharsets.UTF_8));}
    File nativeDir=new File(context.getApplicationInfo().nativeLibraryDir).getCanonicalFile();
    UpdateContract.require(nativeDir.isDirectory()&&nativeDir.getPath().startsWith("/data/app/"),"repair_native_dir_boundary");
    for(String name:new String[]{"lilypad-android-arm64","seraph-admin-android-arm64","seraph-supervisor-android-arm64"}) {
     File binary=new File(nativeDir,name);String expected=backend.getJSONObject("artifacts").getJSONObject(name).getString("sha256");
     UpdateContract.require(binary.isFile()&&binary.canExecute()&&binary.equals(binary.getCanonicalFile())&&UpdateStorage.hash(binary).equals(expected),"repair_native_binary_hash");
    }
    String dir=nativeDir.getAbsolutePath();
    script+="state=/data/adb/seraph/native-host; [ ! -L \"$state/native-bin-dir\" ] && [ ! -L \"$state/native-bin-dir.repair-new\" ] || exit 94\n"+
     "(umask 077; printf '%s\\n' "+quote(dir)+" > \"$state/native-bin-dir.repair-new\"); chown 0:0 \"$state/native-bin-dir.repair-new\"; chmod 600 \"$state/native-bin-dir.repair-new\"; mv \"$state/native-bin-dir.repair-new\" \"$state/native-bin-dir\"\n";
   }
   String helperAction=action.equals("start")?"verify":action.equals("stop-checkpoint")?"checkpoint":action;
   String call=quote(helper.getAbsolutePath())+" -mode "+quote(helperAction)+" -owner "+uid+" -client-owner "+client;
   if(action.equals("restore")) {
    script+="result=$("+call+")\nprintf '%s\\n' \"$result\"\n"+
     "case \"$result\" in *restored=true) label=$(ls -Zd "+quote(app)+" | awk '{print $1}'); chcon -R \"$label\" "+quote(server)+";; esac\n";
   } else if(action.equals("start")) {
    script+=call+" >/dev/null\n"+
     "state=/data/adb/seraph/native-host; [ ! -e \"$state/request\" ] && [ ! -L \"$state/request\" ] || { echo repair_pending_host_request; exit 94; };\n"+
     "request_id=\"$(date +%s)$$\"; tmp=\"$state/request-$request_id.repair\"; (umask 077; printf '%s|start\\n' \"$request_id\" > \"$tmp\"); chmod 600 \"$tmp\"; mv \"$tmp\" \"$state/request\";\n"+
     "tries=0; while :; do response=$(cat \"$state/response\" 2>/dev/null || true); if [ \"$(printf '%s' \"$response\" | cut -d '|' -f 1)\" = \"$request_id\" ]; then [ \"$(printf '%s' \"$response\" | cut -d '|' -f 2)\" = ready ] || { echo repair_start_failed; exit 95; }; break; fi; tries=$((tries+1)); [ \"$tries\" -lt 150 ] || { echo repair_start_unconfirmed; exit 96; }; /system/bin/toybox sleep 1; done\necho repair_native_start_ready\n";
   } else script+=call+"\n";
   if(action.equals("start")&&!commandId.isEmpty()) {
    UpdateContract.require(commandId.matches("[A-Za-z0-9-]{1,80}"),"repair_command_boundary");
    String status=new File(new File(context.getFilesDir().getCanonicalFile(),"seraph-server/run"),"manager-status.json").getAbsolutePath();
    JSONObject ready=new JSONObject().put("schemaVersion",2).put("state","ready").put("error","")
     .put("commandId",commandId).put("action","start").put("controllerPid",android.os.Process.myPid())
     .put("updatedAtUnixMillis",System.currentTimeMillis()).put("independentHostAcknowledged",true);
    // Root child publishes the verified host result even if ColorOS retires
    // the Java controller. Never overwrite a newer command's status.
    script+="status="+quote(status)+"; current=$(cat \"$status\" 2>/dev/null || true)\n"+
     "case \"$current\" in *"+quote(commandId)+"*) tmp=\"$status.repair-ready\"; [ ! -L \"$tmp\" ] || exit 96; (umask 077; printf '%s\\n' "+quote(ready.toString())+" > \"$tmp\"); chown "+uid+":"+uid+" \"$tmp\"; chmod 600 \"$tmp\"; label=$(ls -Zd "+quote(context.getFilesDir().getCanonicalPath())+" | awk '{print $1}'); chcon \"$label\" \"$tmp\"; mv \"$tmp\" \"$status\";; esac\n";
   }
   if(action.equals("apply")){
    script+="label=$(ls -Zd "+quote(app)+" | awk '{print $1}')\nchcon \"$label\" "+quote(server+"/instance/private/game-response-rsa.pem")+" "+quote(server+"/instance/lilypad/config.android-test.yaml")+"\n";
    if(client>=10000)script+="label=$(ls -Zd /data/user/0/com.heavenburnsred.seraph | awk '{print $1}')\nchcon \"$label\" /data/user/0/com.heavenburnsred.seraph/files /data/user/0/com.heavenburnsred.seraph/files/seraph-sdk-client.json\n";
   }
   // ROM hiding modules can leave KSU's global Root shell with app data
   // concealed. Enter only the identity-verified native host mount namespace.
   String entered="set -eu\n[ \"$(id -u)\" = 0 ] || exit 91\n"+
    "/system/bin/sh /data/adb/modules/seraph_native_host/host.sh /data/adb/modules/seraph_native_host /data/adb/seraph/native-host --check-host >/dev/null\n"+
    "host_pid=$(cat /data/adb/seraph/native-host/host.pid)\n"+
    "nsenter -t \"$host_pid\" -m -- /system/bin/sh <<'SERAPH_REPAIR_INTERNAL'\n"+script+"\nSERAPH_REPAIR_INTERNAL\n";
   String result=new RootResourceBroker(context).root(entered,(action.equals("checkpoint")||action.equals("stop-checkpoint"))?180000L:120000L);
   String marker=action.equals("start")?"repair_native_start_ready":action.equals("restore")?"repair_restore_ready":action.equals("apply")?"repair_signed_runtime_ready":"repair_checkpoint_saved";
   UpdateContract.require(result.startsWith(marker),"repair_result_unconfirmed");
   android.util.Log.i("SeraphRepair",result);
  }catch(Exception failure){String message=failure.getMessage();if(message==null)message=failure.getClass().getSimpleName();if(message.length()>256)message=message.substring(0,256);throw new IOException("Repair archive "+action+" not confirmed: "+message,failure);}
 }
 static void restore(Context context)throws IOException{invoke(context,"restore");}
 static void start(Context context,String commandId)throws IOException{invoke(context,"start",commandId);}
 static void signed(Context context)throws IOException{invoke(context,"apply");restoreApkSigning(context);}
 static void stopCheckpoint(Context context)throws IOException{invoke(context,"stop-checkpoint");}
 static void checkpoint(Context context)throws IOException{invoke(context,"checkpoint");}
 private static void restoreApkSigning(Context context) throws IOException {
  File imported=null,pass=null;
  try {
   ClientSigningKey signing=new ClientSigningKey(context);
   if(signing.ready()){android.util.Log.i("SeraphRepair","repair_apk_signing_ready restored=false");return;}
   String id=java.util.UUID.randomUUID().toString().replace("-","");
   imported=new File(context.getCacheDir(),"repair-signing-"+id+".p12");pass=new File(context.getCacheDir(),"repair-signing-"+id+".pass");
   int uid=android.os.Process.myUid();String vault="/data/adb/seraph/repair-vault/r1/client-signing";
   String script="set -eu\n[ \"$(id -u)\" = 0 ] || exit 91\n"+
    "/system/bin/sh /data/adb/modules/seraph_native_host/host.sh /data/adb/modules/seraph_native_host /data/adb/seraph/native-host --check-host >/dev/null\n"+
    "p=$(cat /data/adb/seraph/native-host/host.pid)\nnsenter -t \"$p\" -m -- /system/bin/sh <<'SERAPH_KEY_IMPORT'\nset -eu\n"+
    "v="+quote(vault)+"\n[ -d \"$v\" ] && [ ! -L \"$v\" ] && [ \"$(stat -c '%u:%g:%a' \"$v\")\" = '0:0:700' ] || exit 92\n"+
    "for n in keystore.p12 password.txt SHA256SUMS; do [ -f \"$v/$n\" ] && [ ! -L \"$v/$n\" ] && [ \"$(stat -c '%u:%g:%a:%h' \"$v/$n\")\" = '0:0:600:1' ] || exit 93; done\n(cd \"$v\" && sha256sum -c SHA256SUMS >/dev/null)\n"+
    "[ ! -e "+quote(imported.getAbsolutePath())+" ] && [ ! -L "+quote(imported.getAbsolutePath())+" ] && [ ! -e "+quote(pass.getAbsolutePath())+" ] && [ ! -L "+quote(pass.getAbsolutePath())+" ] || exit 94\n"+
    "cp \"$v/keystore.p12\" "+quote(imported.getAbsolutePath())+"\ncp \"$v/password.txt\" "+quote(pass.getAbsolutePath())+"\n"+
    "chown "+uid+":"+uid+" "+quote(imported.getAbsolutePath())+" "+quote(pass.getAbsolutePath())+"\nchmod 600 "+quote(imported.getAbsolutePath())+" "+quote(pass.getAbsolutePath())+"\n"+
    "label=$(ls -Zd "+quote(context.getCacheDir().getAbsolutePath())+" | awk '{print $1}')\nchcon \"$label\" "+quote(imported.getAbsolutePath())+" "+quote(pass.getAbsolutePath())+"\necho repair_signing_import_staged\nSERAPH_KEY_IMPORT\n";
   String result=new RootResourceBroker(context).root(script,60000L);
   UpdateContract.require(result.equals("repair_signing_import_staged"),"repair_apk_signing_import_unconfirmed");
   byte[] bytes;byte[] password;
   try(java.io.InputStream in=new java.io.FileInputStream(imported)){bytes=UpdateContract.read(in,65536);}
   try(java.io.InputStream in=new java.io.FileInputStream(pass)){password=UpdateContract.read(in,256);}
   char[] chars=new String(password,StandardCharsets.UTF_8).trim().toCharArray();java.util.Arrays.fill(password,(byte)0);
   signing.importPkcs12(bytes,chars);UpdateContract.require(signing.ready(),"repair_apk_signing_probe");
   android.util.Log.i("SeraphRepair","repair_apk_signing_ready restored=true original_certificate_verified=true");
  }catch(Exception e){throw new IOException("APK signing identity recovery not confirmed",e);}
  finally{if(imported!=null)imported.delete();if(pass!=null)pass.delete();}
 }

}
