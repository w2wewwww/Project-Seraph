package org.seraph.manager.tests;

import android.app.Activity;
import android.app.Instrumentation;
import android.content.Context;
import android.content.ContextWrapper;
import android.os.Bundle;
import android.system.Os;
import java.io.File;
import java.io.FileOutputStream;
import java.lang.reflect.Constructor;
import java.lang.reflect.InvocationTargetException;
import java.lang.reflect.Method;
import java.lang.reflect.Proxy;
import java.nio.charset.StandardCharsets;
import java.security.MessageDigest;
import java.util.ArrayList;
import java.util.List;
import java.util.UUID;
import org.json.JSONArray;
import org.json.JSONObject;

/** Isolated master publication fixtures; service calls are recorded without starting or stopping real services. */
public final class MasterSyncInstrumentation extends Instrumentation {
    private Context target;
    private Class<?> master,storage,lifecycle,journal,installedClient;
    private final JSONArray passed=new JSONArray();
    private static void require(boolean value,String reason){if(!value)throw new AssertionError(reason);}
    private static String sha(byte[] raw)throws Exception{StringBuilder b=new StringBuilder();for(byte v:MessageDigest.getInstance("SHA-256").digest(raw))b.append(String.format("%02x",v&255));return b.toString();}
    private Object invoke(Object receiver,Class<?> owner,String name,Class<?>[] types,Object...args)throws Exception{
        Method method=owner.getDeclaredMethod(name,types);method.setAccessible(true);
        try{return method.invoke(receiver,args);}catch(InvocationTargetException error){Throwable cause=error.getCause();if(cause instanceof Exception)throw(Exception)cause;if(cause instanceof Error)throw(Error)cause;throw error;}
    }
    private void write(File file,byte[] raw)throws Exception{invoke(null,storage,"write",new Class<?>[]{File.class,byte[].class},file,raw);}
    private void json(File file,JSONObject value)throws Exception{write(file,(value.toString()+"\n").getBytes(StandardCharsets.UTF_8));}
    private JSONObject signature(File dir)throws Exception{return(JSONObject)invoke(null,master,"signature",new Class<?>[]{File.class},dir);}
    private final class Fixture{
        final File root,stage,instance,current,candidate,backup,work;
        final JSONObject pending,result,oldIdentity;
        final List<String> calls=new ArrayList<>();
        final Object operation;
        Fixture()throws Exception{
            root=new File(target.getCacheDir().getCanonicalFile(),"master-sync-fixture-"+UUID.randomUUID());stage=new File(root,"updates/stage-"+UUID.randomUUID());
            instance=new File(root,"seraph-server/instance");current=new File(instance,"master");work=new File(stage,"master-work");candidate=new File(work,"candidate");
            String id=UUID.randomUUID().toString();backup=new File(instance,"master-previous-"+id);
            for(File dir:new File[]{root,stage,instance,current,work,candidate})invoke(null,storage,"directory",new Class<?>[]{File.class},dir);
            write(new File(current,"MasterSynthetic.json"),"{\"items\":[{\"id\":1}]}\n".getBytes(StandardCharsets.UTF_8));
            byte[] next="{\"items\":[{\"id\":2}]}\n".getBytes(StandardCharsets.UTF_8);write(new File(candidate,"MasterSynthetic.json"),next);oldIdentity=signature(current);
            write(new File(instance,"lilypad/config.android-test.yaml"),"listen: \"127.0.0.1:18443\"\nasset:\n  version: \"old\"\n  hash: \"\"\ndb:\n  dsn: \"synthetic-preserved\"\n".getBytes(StandardCharsets.UTF_8));
            json(new File(instance,"instance.json"),new JSONObject().put("schemaVersion",1).put("instanceId","synthetic-preserved"));
            write(new File(instance,"database-sentinel"),"unchanged-database-sentinel".getBytes(StandardCharsets.UTF_8));
            pending=new JSONObject().put("masterOperationId",id).put("syncMaster",true);
            String tableSHA=sha(next),listSHA=sha(("MasterSynthetic.json:"+tableSHA+"\n").getBytes(StandardCharsets.UTF_8));
            result=new JSONObject().put("schemaVersion",1).put("kind","seraph-android-master-sync").put("complete",true).put("operationId",id)
                    .put("tableCount",1).put("jsonTableCount",1).put("totalRows",1).put("masterSha256",listSHA).put("fileListSha256",listSHA)
                    .put("legacyRetainedTables",new JSONArray()).put("catalog",new JSONObject().put("version","release_8").put("id",repeat('a',40)).put("md5",repeat('b',32)).put("sha256",repeat('c',64)))
                    .put("files",new JSONArray().put(new JSONObject().put("name","MasterSynthetic.json").put("bytes",next.length).put("sha256",tableSHA).put("rows",1).put("format","memorypack")));
            json(new File(work,"result.json"),result);
            Context isolated=new ContextWrapper(target){@Override public File getFilesDir(){return root;}};
            Object log=Proxy.newProxyInstance(target.getClassLoader(),new Class<?>[]{journal},(p,m,a)->null);
            Object service=Proxy.newProxyInstance(target.getClassLoader(),new Class<?>[]{lifecycle},(p,m,a)->{
                calls.add(m.getName()+":"+(m.getName().equals("execute")?a[0]:"health"));
                if(m.getName().equals("healthy"))require(((JSONObject)a[0]).getString("masterSha256").equals(oldIdentity.getString("masterSha256")),"rollback-health-digest");
                return new JSONObject().put("ok",true);
            });
            Constructor<?> constructor=master.getDeclaredConstructor(Context.class,JSONObject.class,File.class,journal,lifecycle);constructor.setAccessible(true);operation=constructor.newInstance(isolated,pending,stage,log,service);
        }
        void snapshot()throws Exception{invoke(operation,master,"snapshot",new Class<?>[0]);}
        void promote()throws Exception{invoke(operation,master,"promote",new Class<?>[]{JSONObject.class},result);}
        void rollback()throws Exception{invoke(operation,master,"rollback",new Class<?>[]{boolean.class,installedClient},true,null);}
        void preserved()throws Exception{
            require(signature(current).getString("fileListSha256").equals(oldIdentity.getString("fileListSha256")),"rollback-old-tables");
            require(new File(instance,"database-sentinel").length()=="unchanged-database-sentinel".length(),"database-was-touched");
        }
    }
    private static String repeat(char c,int n){char[] b=new char[n];java.util.Arrays.fill(b,c);return new String(b);}
    private JSONObject typeEvidence(String tableSHA)throws Exception{
        JSONObject classes=new JSONObject().put("MasterSyntheticList",new JSONObject().put("gen","Object").put("fields",new JSONArray().put(new JSONArray().put("items").put("MasterSynthetic[]"))))
                .put("MasterSynthetic",new JSONObject().put("gen","Object").put("fields",new JSONArray().put(new JSONArray().put("id").put("int"))));
        return new JSONObject().put("format","lilypad-master-types/1").put("sourceKind","il2cpp-metadata").put("sourceSha256",repeat('a',64))
                .put("files",new JSONObject().put("MasterSynthetic.json",tableSHA)).put("schema",new JSONObject().put("classes",classes).put("enums",new JSONArray()));
    }
    private void typeCases()throws Exception{
        Fixture f=new Fixture();File currentTypes=new File(f.current,".save-sync-master-types");
        String oldSHA=(String)invoke(null,storage,"hash",new Class<?>[]{File.class},new File(f.current,"MasterSynthetic.json"));
        write(currentTypes,typeEvidence(oldSHA).toString().getBytes(StandardCharsets.UTF_8));
        f.oldIdentity.put("masterTypesSha256",signature(f.current).getString("masterTypesSha256"));
        String next=typeEvidence(f.result.getJSONArray("files").getJSONObject(0).getString("sha256")).toString();
        f.result.put("metadataSha256",repeat('a',64)).put("masterTypesJson",next).put("masterTypesSha256",sha(next.getBytes(StandardCharsets.UTF_8)));
        json(new File(f.work,"result.json"),f.result);f.promote();JSONObject published=signature(f.current);
        require(published.getString("masterSha256").equals(f.result.getString("masterSha256"))&&published.getInt("fileCount")==1&&
                published.getString("masterTypesSha256").equals(f.result.getString("masterTypesSha256")),"type-publication-payload-identity");
        require((Boolean)invoke(f.operation,master,"sameFiles",new Class<?>[]{JSONObject.class},f.result),"same-type-evidence-rejected");
        write(currentTypes,(next+"\n").getBytes(StandardCharsets.UTF_8));
        require(!(Boolean)invoke(f.operation,master,"sameFiles",new Class<?>[]{JSONObject.class},f.result),"changed-type-evidence-needs-no-reload");
        write(currentTypes,next.getBytes(StandardCharsets.UTF_8));f.rollback();f.preserved();
        require(signature(f.current).getString("masterTypesSha256").equals(f.oldIdentity.getString("masterTypesSha256")),"type-proof-not-restored");
        byte[] restored=(byte[])invoke(null,storage,"read",new Class<?>[]{File.class,int.class},currentTypes,2*1024*1024);
        write(currentTypes,(new String(restored,StandardCharsets.UTF_8)+"\n").getBytes(StandardCharsets.UTF_8));
        f.pending.put("masterSnapshot",true);
        try{f.rollback();throw new AssertionError("altered-rollback-type-proof-accepted");}catch(Exception expected){require(expected.getMessage().contains("backup_missing"),"wrong-type-rollback-error");}
        passed.put("type-evidence-publication-reload-and-exact-rollback-binding");
    }
    private void resourceCases()throws Exception{
        Class<?> resources=Class.forName("org.seraph.manager.MasterResourceSync",true,target.getClassLoader());
        Class<?> files=Class.forName("org.seraph.manager.RootUpdateFiles",true,target.getClassLoader());
        Class<?>[] publication={String.class,String.class,String.class,String.class,String.class};
        String before=repeat('a',64),next=repeat('b',64),other=repeat('c',64),fileSHA=repeat('d',64);
        require((Boolean)invoke(null,files,"publicationRequired",publication,before,fileSHA,before,fileSHA,next),"resource-first-publication-rejected");
        require(!(Boolean)invoke(null,files,"publicationRequired",publication,next,fileSHA,before,"missing",next),"committed-retry-consumed-rollback-slot");
        for(String[] change:new String[][]{{other,fileSHA},{before,other}}){try{
            invoke(null,files,"publicationRequired",publication,change[0],change[1],before,fileSHA,next);throw new AssertionError("resource-external-publication-overwritten");
        }catch(java.io.IOException expected){require(expected.getMessage().contains("source_changed"),"wrong-resource-publication-error");}}
        Class<?>[] rollback={String.class,String.class,String.class};
        require((Boolean)invoke(null,files,"rollbackRequired",rollback,next,next,before),"owned-resource-rollback-rejected");
        require(!(Boolean)invoke(null,files,"rollbackRequired",rollback,before,next,before),"resource-rollback-recovery-not-idempotent");
        require(!(Boolean)invoke(null,files,"rollbackRequired",rollback,"builtin",next,"builtin"),"builtin-rollback-recovery-rejected");
        try{invoke(null,files,"rollbackRequired",rollback,other,next,before);throw new AssertionError("resource-external-rollback-overwritten");}
        catch(java.io.IOException expected){require(expected.getMessage().contains("external_selection_changed"),"wrong-resource-rollback-error");}
        passed.put("resource-publication-idempotence-and-owned-rollback-boundaries");

        File root=new File(target.getCacheDir().getCanonicalFile(),"master-resource-fixture-"+UUID.randomUUID());
        File stage=new File(root,"updates/stage-"+UUID.randomUUID()),work=new File(stage,"master-work"),cache=new File(stage.getParentFile(),"master-cache");
        for(File dir:new File[]{root,stage,work,cache})invoke(null,storage,"directory",new Class<?>[]{File.class},dir);
        byte[] catalogBytes=new byte[256];for(int i=0;i<catalogBytes.length;i++)catalogBytes[i]=(byte)i;
        StringBuilder md5=new StringBuilder();for(byte v:MessageDigest.getInstance("MD5").digest(catalogBytes))md5.append(String.format("%02x",v&255));
        JSONObject catalog=new JSONObject().put("version","next_release_7").put("id",repeat('e',40)).put("md5",md5.toString()).put("sha256",sha(catalogBytes));
        File cached=new File(cache,"catalog-"+md5+".bin");write(cached,catalogBytes);
        Context isolated=new ContextWrapper(target){@Override public File getFilesDir(){return root;}};
        Object log=Proxy.newProxyInstance(target.getClassLoader(),new Class<?>[]{journal},(p,m,a)->null);
        Constructor<?> constructor=resources.getDeclaredConstructor(Context.class,JSONObject.class,File.class,File.class,journal);constructor.setAccessible(true);
        Object operation=constructor.newInstance(isolated,new JSONObject(),stage,work,log);
        Object bundle=invoke(operation,resources,"prepareBundle",new Class<?>[]{JSONObject.class},catalog);
        java.lang.reflect.Field rawField=bundle.getClass().getField("rawSelection"),selectionField=bundle.getClass().getField("selection");
        byte[] raw=(byte[])rawField.get(bundle);JSONObject selected=(JSONObject)selectionField.get(bundle);
        require(selected.getString("resourceVersion").equals("next_release_7")&&selected.getString("catalogSha256").equals(sha(catalogBytes)),"signed-selection-identity");
        require((Boolean)invoke(null,resources,"matches",new Class<?>[]{JSONObject.class,JSONObject.class},selected,catalog),"matching-resource-catalog-rejected");
        JSONObject older=new JSONObject(catalog.toString()).put("version","previous_release_2");
        JSONObject olderSelection=(JSONObject)invoke(null,resources,"selection",new Class<?>[]{JSONObject.class},older);
        require(olderSelection.getString("resourceVersion").equals("previous_release_2"),"resource-version-order-gate");
        require(!(Boolean)invoke(null,resources,"matches",new Class<?>[]{JSONObject.class,JSONObject.class},selected,older),"master-resource-mismatch-accepted");
        Object repeated=invoke(operation,resources,"prepareBundle",new Class<?>[]{JSONObject.class},catalog);
        require(java.util.Arrays.equals(raw,(byte[])rawField.get(repeated)),"resource-selection-digest-not-stable");
        require(!(Boolean)invoke(bundle,bundle.getClass(),"hasProgram",new Class<?>[0]),"resource-sync-carried-apks");
        passed.put("keystore-signed-catalog-pair-and-stable-resource-selection");
        byte[] corrupted=catalogBytes.clone();corrupted[10]^=1;write(cached,corrupted);
        try{invoke(operation,resources,"prepareBundle",new Class<?>[]{JSONObject.class},catalog);throw new AssertionError("corrupt-master-catalog-signed");}
        catch(java.io.IOException expected){require(expected.getMessage().contains("catalog_integrity"),"wrong-catalog-corruption-error");}
        write(cached,catalogBytes);Os.chmod(cached.getPath(),0644);
        try{invoke(operation,resources,"prepareBundle",new Class<?>[]{JSONObject.class},catalog);throw new AssertionError("nonprivate-master-catalog-signed");}
        catch(java.io.IOException expected){require(expected.getMessage().contains("cache_boundary"),"wrong-catalog-owner-error");}
        Os.chmod(cached.getPath(),0600);passed.put("corrupt-and-nonprivate-master-catalog-rejected-before-publication");
    }
    private void commandCases()throws Exception{
        Class<?> type=Class.forName("org.seraph.manager.ServiceCommands",true,target.getClassLoader());
        Class<?>[] args={JSONObject.class,String.class,String.class,boolean.class};String id="new-command";
        JSONObject old=new JSONObject().put("schemaVersion",2).put("commandId","old-command").put("action","start").put("state","ready");
        require(!(Boolean)invoke(null,type,"completed",args,old,id,"start",false),"stale-status-accepted");
        try{invoke(null,type,"completed",args,old,id,"start",true);throw new AssertionError("superseded-command-accepted");}catch(java.io.IOException expected){require(expected.getMessage().contains("superseded"),"wrong-superseded-error");}
        JSONObject now=new JSONObject(old.toString()).put("commandId",id);
        require((Boolean)invoke(null,type,"completed",args,now,id,"start",false),"fresh-command-rejected");
        for(String state:new String[]{"failed","interrupted","reboot-required"}){now.put("state",state);try{invoke(null,type,"completed",args,now,id,"start",false);throw new AssertionError("failure-accepted");}catch(java.io.IOException expected){require(expected.getMessage().contains(state),"wrong-command-error");}}
        now.put("state","stopped");require(!(Boolean)invoke(null,type,"completed",args,now,id,"start",false),"wrong-action-terminal-accepted");
        passed.put("fresh-command-and-stale-superseded-failure-states");
    }
    @Override public void onCreate(Bundle args){start();}
    @Override public void onStart(){Bundle out=new Bundle();try{
        target=getTargetContext();master=Class.forName("org.seraph.manager.MasterSync",true,target.getClassLoader());storage=Class.forName("org.seraph.manager.UpdateStorage",true,target.getClassLoader());
        lifecycle=Class.forName("org.seraph.manager.MasterSync$Lifecycle",true,target.getClassLoader());journal=Class.forName("org.seraph.manager.MasterSync$Journal",true,target.getClassLoader());
        installedClient=Class.forName("org.seraph.manager.InstalledClient",true,target.getClassLoader());
        for(String output:new String[]{"master_catalogs_copied","SELinux: Loaded file context from:\n\t/system/etc/selinux/plat_file_contexts\nmaster_catalogs_copied\n"})
            require((Boolean)invoke(null,master,"catalogCaptureAcknowledged",new Class<?>[]{String.class},output),"catalog-terminal-confirmation-rejected");
        for(String output:new String[]{"","not_master_catalogs_copied","master_catalogs_copied\nfailed","prefix master_catalogs_copied suffix"})
            require(!(Boolean)invoke(null,master,"catalogCaptureAcknowledged",new Class<?>[]{String.class},output),"catalog-invalid-confirmation-accepted");
        passed.put("catalog-terminal-confirmation-and-selinux-diagnostics");
        commandCases();
        resourceCases();
        typeCases();
        Fixture first=new Fixture();first.snapshot();first.pending.put("masterPhase","promoting");Os.rename(first.current.getPath(),first.backup.getPath());first.promote();
        require(first.pending.getBoolean("masterPublished")&&signature(first.current).getString("masterSha256").equals(first.result.getString("masterSha256")),"first-rename-recovery");
        first.rollback();first.preserved();require(first.calls.size()==3,"rollback-command-sequence");passed.put("interrupted-after-first-rename-and-rollback");
        Fixture second=new Fixture();second.snapshot();second.pending.put("masterPhase","promoting");Os.rename(second.current.getPath(),second.backup.getPath());Os.rename(second.candidate.getPath(),second.current.getPath());second.promote();
        second.rollback();second.rollback();second.preserved();passed.put("interrupted-after-second-rename-and-consumed-backup-recovery");
        Fixture collision=new Fixture();collision.promote();invoke(null,storage,"directory",new Class<?>[]{File.class},collision.candidate);
        try{collision.promote();throw new AssertionError("ambiguous-directories-accepted");}catch(Exception expected){require(expected.getMessage().contains("ambiguous"),"wrong-collision-error");}
        require(collision.backup.isDirectory(),"collision-deleted-backup");passed.put("ambiguous-directory-collision-rejected");
        Fixture changed=new Fixture();changed.promote();write(new File(changed.instance,"lilypad/config.android-test.yaml"),"external-edit\n".getBytes(StandardCharsets.UTF_8));
        try{changed.rollback();throw new AssertionError("external-config-edit-overwritten");}catch(Exception expected){require(expected.getMessage().contains("config_changed"),"wrong-config-error");}
        require(changed.backup.isDirectory(),"external-edit-deleted-backup");passed.put("external-config-change-preserved");
        out.putString("result",new JSONObject().put("ok",true).put("checks",passed).put("realServiceCommands",0).put("officialDataAccessed",false).toString());finish(Activity.RESULT_OK,out);
    }catch(Throwable error){out.putString("result",new JSONObjectBuilder().failure(error,passed));finish(Activity.RESULT_CANCELED,out);}}
    private static final class JSONObjectBuilder{String failure(Throwable e,JSONArray passed){try{return new JSONObject().put("ok",false).put("error",e.toString()).put("checks",passed).toString();}catch(Exception ignored){return e.toString();}}}
}
