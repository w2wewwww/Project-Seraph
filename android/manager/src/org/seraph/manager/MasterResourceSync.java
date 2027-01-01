package org.seraph.manager;

import android.content.Context;
import android.system.Os;
import android.system.OsConstants;
import android.system.StructStat;
import java.io.File;
import java.io.FileInputStream;
import java.io.FileOutputStream;
import java.nio.charset.StandardCharsets;
import java.security.MessageDigest;
import java.util.LinkedHashMap;
import java.util.Map;
import java.util.UUID;
import java.util.zip.ZipEntry;
import java.util.zip.ZipOutputStream;
import org.json.JSONArray;
import org.json.JSONObject;
import org.seraph.offline.updates.UpdateContract;

/** Publishes the same verified catalog used to decode the server master. */
final class MasterResourceSync {
    private final Context context;
    private final JSONObject pending;
    private final MasterSync.Journal journal;
    private final File stage, cache;
    private UpdateContract.Bundle bundle;

    MasterResourceSync(Context context, JSONObject pending, File updateStage, File work, MasterSync.Journal journal) {
        this.context=context; this.pending=pending; this.journal=journal;
        stage=new File(work,"client-resources"); cache=new File(updateStage.getParentFile(),"master-cache");
    }
    static JSONObject selection(JSONObject catalog) throws Exception {
        JSONObject value=new JSONObject().put("schemaVersion",1).put("kind","seraph-resource-selection")
                .put("package",UpdateContract.PACKAGE).put("resourceVersion",catalog.getString("version"))
                .put("catalogId",catalog.getString("id")).put("catalogMd5",catalog.getString("md5"))
                .put("catalogSha256",catalog.getString("sha256"));
        return UpdateContract.parseSelection(bytes(value));
    }
    static boolean matches(JSONObject value, JSONObject catalog) throws Exception {
        JSONObject expected=selection(catalog);
        if(value==null)return false;
        for(String name:new String[]{"resourceVersion","catalogId","catalogMd5","catalogSha256"})
            if(!expected.getString(name).equals(value.optString(name)))return false;
        return true;
    }
    private static byte[] bytes(JSONObject value) {return(value.toString()+"\n").getBytes(StandardCharsets.UTF_8);}
    private void copyCatalog(File source, File target, JSONObject catalog) throws Exception {
        UpdateStorage.directory(source.getParentFile()); UpdateStorage.directory(target.getParentFile());
        UpdateContract.require(source.getAbsoluteFile().equals(source.getCanonicalFile()),"master_resource_cache_path");
        File temporary=new File(target.getParentFile(),".catalog-"+UUID.randomUUID());
        try {
            try(FileInputStream input=new FileInputStream(Os.open(source.getPath(),OsConstants.O_RDONLY|OsConstants.O_CLOEXEC|OsConstants.O_NOFOLLOW,0))) {
                StructStat before=Os.fstat(input.getFD());
                UpdateContract.require(OsConstants.S_ISREG(before.st_mode)&&before.st_uid==android.os.Process.myUid()&&before.st_nlink==1&&
                        (before.st_mode&0777)==0600&&before.st_size>=32&&before.st_size<=64L*1024*1024,"master_resource_cache_boundary");
                MessageDigest sha=MessageDigest.getInstance("SHA-256"),md5=MessageDigest.getInstance("MD5");
                long size=0;byte[] block=new byte[131072];int n;
                try(FileOutputStream output=new FileOutputStream(Os.open(temporary.getPath(),OsConstants.O_WRONLY|OsConstants.O_CLOEXEC|
                        OsConstants.O_CREAT|OsConstants.O_EXCL|OsConstants.O_NOFOLLOW,0600))) {
                    while((n=input.read(block))!=-1){size+=n;UpdateContract.require(n>0&&size<=before.st_size,"master_resource_cache_changed");
                        sha.update(block,0,n);md5.update(block,0,n);output.write(block,0,n);}
                    StructStat after=Os.fstat(input.getFD()),named=Os.lstat(source.getPath());
                    UpdateContract.require(size==before.st_size&&before.st_size==after.st_size&&before.st_mtime==after.st_mtime&&
                            before.st_dev==named.st_dev&&before.st_ino==named.st_ino,"master_resource_cache_changed");
                    UpdateContract.require(UpdateContract.hexBytes(sha.digest()).equals(catalog.getString("sha256"))&&
                            UpdateContract.hexBytes(md5.digest()).equals(catalog.getString("md5")),"master_resource_catalog_integrity");
                    output.getFD().sync();
                }
            }
            Os.rename(temporary.getPath(),target.getPath());UpdateStorage.syncDirectory(target.getParentFile());
        } finally {if(temporary.exists())temporary.delete();}
    }
    /** A normal signed resource update, with no original APKs or account data. */
    UpdateContract.Bundle prepareBundle(JSONObject catalog) throws Exception {
        JSONObject selected=selection(catalog);UpdateStorage.directory(stage);
        File binary=new File(stage,"resources/catalog.bin"),hash=new File(stage,"resources/catalog.hash");
        copyCatalog(new File(cache,"catalog-"+catalog.getString("md5")+".bin"),binary,catalog);
        UpdateStorage.write(hash,(catalog.getString("md5")+"\n").getBytes(StandardCharsets.US_ASCII));
        byte[] rawSelection=bytes(selected);ClientSigningKey key=new ClientSigningKey(context);
        byte[] certificate=key.certificate(),selectionSignature=key.sign(rawSelection);
        JSONArray entries=new JSONArray();
        for(File file:new File[]{binary,hash})entries.put(new JSONObject().put("path","resources/"+file.getName())
                .put("bytes",file.length()).put("sha256",UpdateStorage.hash(file)));
        JSONObject manifest=new JSONObject().put("schemaVersion",1).put("kind","seraph-android-update")
                .put("package",UpdateContract.PACKAGE).put("selectionSha256",UpdateContract.sha256(rawSelection)).put("entries",entries);
        byte[] raw=bytes(manifest);
        Map<String,byte[]> metadata=new LinkedHashMap<>();metadata.put("update.json",raw);metadata.put("update.sig",key.sign(raw));
        metadata.put("signer.der",certificate);metadata.put("selection.json",rawSelection);metadata.put("selection.sig",selectionSignature);
        for(Map.Entry<String,byte[]> entry:metadata.entrySet())UpdateStorage.write(new File(stage,entry.getKey()),entry.getValue());
        File archive=new File(stage,"bundle.zip"),temporary=new File(stage,".bundle-"+UUID.randomUUID());
        try {
            try(FileOutputStream file=new FileOutputStream(Os.open(temporary.getPath(),OsConstants.O_WRONLY|OsConstants.O_CLOEXEC|
                    OsConstants.O_CREAT|OsConstants.O_EXCL|OsConstants.O_NOFOLLOW,0600));ZipOutputStream zip=new ZipOutputStream(file)) {
                zip.setLevel(0);
                for(Map.Entry<String,byte[]> entry:metadata.entrySet()){zip.putNextEntry(new ZipEntry(entry.getKey()));zip.write(entry.getValue());zip.closeEntry();}
                byte[] block=new byte[131072];
                for(int i=0;i<entries.length();i++) {
                    JSONObject entry=entries.getJSONObject(i);zip.putNextEntry(new ZipEntry(entry.getString("path")));
                    MessageDigest digest=MessageDigest.getInstance("SHA-256");long size=0;
                    try(FileInputStream input=new FileInputStream(Os.open(new File(stage,entry.getString("path")).getPath(),
                            OsConstants.O_RDONLY|OsConstants.O_CLOEXEC|OsConstants.O_NOFOLLOW,0))) {
                        int n;while((n=input.read(block))!=-1){size+=n;UpdateContract.require(n>0&&size<=entry.getLong("bytes"),"master_resource_zip_changed");
                            digest.update(block,0,n);zip.write(block,0,n);}
                    }
                    UpdateContract.require(size==entry.getLong("bytes")&&UpdateContract.hexBytes(digest.digest()).equals(entry.getString("sha256")),"master_resource_zip_changed");
                    zip.closeEntry();
                }
                zip.finish();zip.flush();file.getFD().sync();
            }
            Os.rename(temporary.getPath(),archive.getPath());UpdateStorage.syncDirectory(stage);
        } finally {if(temporary.exists())temporary.delete();}
        UpdateContract.Bundle prepared=UpdateContract.inspect(archive,new UpdateRegistry(context).signer);
        new UpdateStorage(context).verifyExtracted(stage,prepared);return prepared;
    }
    boolean hasJournal(){return pending.has("masterResources");}
    private JSONObject record() throws Exception {
        JSONObject value=pending.getJSONObject("masterResources");
        String before=value.getString("beforeDigest"),beforeFile=value.getString("beforeFileSha256");
        UpdateContract.require(value.optInt("schemaVersion")==1&&(RootUpdateFiles.BUILTIN.equals(before)||UpdateContract.hex(before,64))&&
                ("missing".equals(beforeFile)||UpdateContract.hex(beforeFile,64))&&UpdateContract.hex(value.getString("targetDigest"),64),"master_resource_journal_boundary");
        selection(value.getJSONObject("catalog"));return value;
    }
    private void prepareCatalogRepairIfNeeded(RootUpdateFiles files, InstalledClient installed, JSONObject catalog,
                                              JSONObject currentSelection) throws Exception {
        try { files.verifyCatalog(installed,currentSelection); }
        catch(java.io.IOException error) {
            if(error.getMessage()==null||!error.getMessage().contains("resource_catalog_permissions"))throw error;
            bundle=prepareBundle(catalog);
        }
    }
    void prepare(InstalledClient installed, JSONObject result) throws Exception {
        UpdateContract.require(installed!=null&&installed.supportsResources(),"master_resource_client_required");
        JSONObject catalog=result.getJSONObject("catalog");RootUpdateFiles files=new RootUpdateFiles(context);UpdateRegistry registry=new UpdateRegistry(context);
        RootUpdateFiles.Pointer current=files.read(installed,registry,false);JSONObject value;
        if(hasJournal()) {
            value=record();UpdateContract.require(matches(selection(value.getJSONObject("catalog")),catalog),"master_resource_journal_catalog_changed");
            RootUpdateFiles.publicationRequired(current.digest,current.fileSha,value.getString("beforeDigest"),value.getString("beforeFileSha256"),value.getString("targetDigest"));
            if(!value.getString("targetDigest").equals(value.getString("beforeDigest"))) {
                bundle=prepareBundle(catalog);UpdateContract.require(UpdateContract.sha256(bundle.rawSelection).equals(value.getString("targetDigest")),"master_resource_journal_selection_changed");
            } else {
                UpdateContract.require(matches(current.selection,catalog),"master_resource_selection_changed");
                prepareCatalogRepairIfNeeded(files,installed,catalog,current.selection);
            }
        } else {
            String digest=current.digest;
            if(!matches(current.selection,catalog)){bundle=prepareBundle(catalog);digest=UpdateContract.sha256(bundle.rawSelection);}
            else prepareCatalogRepairIfNeeded(files,installed,catalog,current.selection);
            value=new JSONObject().put("schemaVersion",1).put("beforeDigest",current.digest).put("beforeFileSha256",current.fileSha)
                    .put("targetDigest",digest).put("catalog",new JSONObject(catalog.toString()));
            pending.put("masterResources",value);journal.save(pending); // Persist intent before either catalog pointer can change.
        }
    }
    JSONObject publish(InstalledClient installed, JSONObject result) throws Exception {
        if(!hasJournal())prepare(installed,result);
        JSONObject value=record();RootUpdateFiles files=new RootUpdateFiles(context);UpdateRegistry registry=new UpdateRegistry(context);
        files.requireStopped(installed);
        if(!value.getString("targetDigest").equals(value.getString("beforeDigest"))||bundle!=null) {
            if(bundle==null)prepare(installed,result);
            new UpdateStorage(context).verifyExtracted(stage,bundle);
            files.publish(installed,registry,stage,bundle,value.getString("beforeDigest"),value.getString("beforeFileSha256"));
        }
        RootUpdateFiles.Pointer active=files.read(installed,registry,false);
        UpdateContract.require(active.digest.equals(value.getString("targetDigest"))&&matches(active.selection,result.getJSONObject("catalog")),"master_resource_publication_unconfirmed");
        files.verifyCatalog(installed,active.selection);
        pending.put("masterResourcesPublished",true);journal.save(pending);
        return new JSONObject().put("verified",true).put("resourceVersion",active.selection.getString("resourceVersion"))
                .put("catalogId",active.selection.getString("catalogId")).put("catalogMd5",active.selection.getString("catalogMd5"))
                .put("catalogSha256",active.selection.getString("catalogSha256")).put("selectionSha256",active.digest)
                .put("changed",!value.getString("beforeDigest").equals(active.digest));
    }
    JSONObject rollback(InstalledClient installed) throws Exception {
        if(!hasJournal())return new JSONObject().put("requested",false);
        JSONObject value=record();boolean changed=!value.getString("beforeDigest").equals(value.getString("targetDigest"));
        if(changed) {
            UpdateContract.require(installed!=null,"master_resource_rollback_client_required");
            new RootUpdateFiles(context).rollbackPublished(installed,new UpdateRegistry(context),stage,
                    value.getString("targetDigest"),value.getString("beforeDigest"));
        }
        return new JSONObject().put("requested",true).put("restored",true).put("changed",changed).put("selectionSha256",value.getString("beforeDigest"));
    }
    void clearJournal(){pending.remove("masterResources");pending.remove("masterResourcesPublished");bundle=null;}
}
