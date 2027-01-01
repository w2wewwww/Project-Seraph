import java.io.InputStream;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.security.MessageDigest;
import java.util.*;
import java.util.regex.*;
import java.util.zip.*;

import com.android.tools.smali.dexlib2.dexbacked.DexBackedDexFile;
import com.android.tools.smali.dexlib2.dexbacked.reference.DexBackedStringReference;
import com.android.tools.smali.dexlib2.iface.*;
import com.android.tools.smali.dexlib2.iface.instruction.*;
import com.android.tools.smali.dexlib2.iface.reference.*;

/** Static declarations and semantic JSON/config keys only. Encoded field values,
 * arbitrary string literals, tokens, key material and account values are omitted. */
public final class InspectSdkDex {
    private static final Pattern KEY = Pattern.compile("[A-Za-z_][A-Za-z0-9_.-]{0,95}");
    private static final Pattern ROUTE = Pattern.compile("(?:auth|payment|migration|moderate|linked)/[A-Za-z0-9_./-]+");

    static Map<String,Object> object(Object... pairs) {
        Map<String,Object> result = new LinkedHashMap<>();
        for (int i=0; i<pairs.length; i+=2) result.put((String)pairs[i], pairs[i+1]);
        return result;
    }
    static String json(Object value) {
        if (value == null) return "null";
        if (value instanceof Number || value instanceof Boolean) return value.toString();
        if (value instanceof Map) {
            List<String> parts = new ArrayList<>();
            for (Object raw : ((Map<?,?>)value).entrySet()) {
                Map.Entry<?,?> entry = (Map.Entry<?,?>)raw;
                parts.add(json(entry.getKey().toString())+":"+json(entry.getValue()));
            }
            return "{"+String.join(",",parts)+"}";
        }
        if (value instanceof Iterable) {
            List<String> parts = new ArrayList<>();
            for (Object item : (Iterable<?>)value) parts.add(json(item));
            return "["+String.join(",",parts)+"]";
        }
        String text = value.toString(); StringBuilder result = new StringBuilder("\"");
        for (int i=0; i<text.length(); i++) {
            char c = text.charAt(i);
            if (c=='\\' || c=='\"') result.append('\\').append(c);
            else if (c<32) result.append(String.format("\\u%04x",(int)c));
            else result.append(c);
        }
        return result.append('"').toString();
    }
    static String descriptor(MethodReference ref) {
        return ref.getDefiningClass()+"->"+ref.getName()+"("+String.join("",ref.getParameterTypes())+")"+ref.getReturnType();
    }
    static int[] registers(Instruction instruction) {
        if (instruction instanceof FiveRegisterInstruction) {
            FiveRegisterInstruction f=(FiveRegisterInstruction)instruction;
            return Arrays.copyOf(new int[]{f.getRegisterC(),f.getRegisterD(),f.getRegisterE(),f.getRegisterF(),f.getRegisterG()},f.getRegisterCount());
        }
        if (instruction instanceof RegisterRangeInstruction) {
            RegisterRangeInstruction r=(RegisterRangeInstruction)instruction;
            int[] result=new int[r.getRegisterCount()];
            for (int i=0;i<result.length;i++) result[i]=r.getStartRegister()+i;
            return result;
        }
        return new int[0];
    }
    static Map<String,Object> method(Method method) {
        Map<Integer,String> strings=new HashMap<>();
        Map<Integer,Map<String,Object>> origins=new HashMap<>();
        Map<String,Object> pending=null;
        List<Object> keys=new ArrayList<>();
        List<Object> routes=new ArrayList<>();
        Set<String> calls=new LinkedHashSet<>();
        MethodImplementation implementation=method.getImplementation();
        int address=0, literalCount=0;
        if (implementation!=null) for (Object rawInstruction : implementation.getInstructions()) {
            Instruction instruction=(Instruction)rawInstruction;
            String opcode=instruction.getOpcode().name();
            if (opcode.startsWith("CONST_STRING") && instruction instanceof OneRegisterInstruction && instruction instanceof ReferenceInstruction) {
                String literal=((DexBackedStringReference)((ReferenceInstruction)instruction).getReference()).getString();
                int destination=((OneRegisterInstruction)instruction).getRegisterA();
                strings.put(destination,literal);
                origins.put(destination,object("type","Ljava/lang/String;","source","redacted-string-literal"));
                literalCount++;
                Matcher route=ROUTE.matcher(literal);
                while (route.find()) routes.add(object("codeAddress",address,"pathFragment",route.group()));
            } else if (opcode.startsWith("MOVE_RESULT") && instruction instanceof OneRegisterInstruction) {
                int destination=((OneRegisterInstruction)instruction).getRegisterA(); strings.remove(destination);
                if (pending!=null) origins.put(destination,pending); else origins.remove(destination);
                pending=null;
            } else if (opcode.startsWith("MOVE") && instruction instanceof TwoRegisterInstruction) {
                TwoRegisterInstruction move=(TwoRegisterInstruction)instruction;
                if (strings.containsKey(move.getRegisterB())) strings.put(move.getRegisterA(),strings.get(move.getRegisterB())); else strings.remove(move.getRegisterA());
                if (origins.containsKey(move.getRegisterB())) origins.put(move.getRegisterA(),origins.get(move.getRegisterB())); else origins.remove(move.getRegisterA());
            } else if (opcode.startsWith("INVOKE") && instruction instanceof ReferenceInstruction && ((ReferenceInstruction)instruction).getReference() instanceof MethodReference) {
                MethodReference ref=(MethodReference)((ReferenceInstruction)instruction).getReference();
                String call=descriptor(ref); calls.add(call);
                int[] arguments=registers(instruction);
                int first=opcode.startsWith("INVOKE_STATIC") ? 0 : 1;
                String owner=ref.getDefiningClass(); String name=ref.getName();
                boolean jsonObject=owner.equals("Lorg/json/JSONObject;");
                boolean jsonMap=owner.equals("Ljava/util/Map;") || owner.equals("Ljava/util/HashMap;") || owner.equals("Ljava/util/LinkedHashMap;") || owner.equals("Ljava/util/TreeMap;");
                boolean bundleKey=owner.equals("Landroid/os/Bundle;");
                boolean configKey=owner.toLowerCase(Locale.ROOT).contains("config") || name.equals("setConfig") || name.equals("getConfig") || owner.toLowerCase(Locale.ROOT).contains("oauth");
                boolean httpHeader=(owner.endsWith("/HttpRequest;") || owner.endsWith("/HttpResponse;") || owner.endsWith("/SignedRequestWithHeaders;")) &&
                    (name.equals("getHeader") || name.equals("setHeader") || name.equals("setRequestHeader") || name.equals("removeRequestHeader"));
                boolean keyOperation=name.startsWith("put") || name.startsWith("get") || name.startsWith("opt") || name.startsWith("set") || name.equals("has") || name.equals("containsKey") || name.equals("addParameter");
                boolean firstKeyType = ref.getParameterTypes().size()>0 &&
                    (ref.getParameterTypes().get(0).toString().equals("Ljava/lang/String;") ||
                     (jsonMap && ref.getParameterTypes().get(0).toString().equals("Ljava/lang/Object;")));
                if ((jsonObject || jsonMap || bundleKey || configKey || httpHeader) && keyOperation && arguments.length>first && firstKeyType) {
                    String key=strings.get(arguments[first]);
                    if (key!=null && KEY.matcher(key).matches()) {
                        Map<String,Object> item=object("codeAddress",address,"key",key,"callee",call,"kind",jsonObject ? (name.startsWith("put") ? "json-write" : "json-read") : jsonMap ? "map-key" : bundleKey ? "bundle-key" : httpHeader ? "http-header" : "config-or-oauth-key");
                        if (name.startsWith("put") || name.startsWith("set")) {
                            if (arguments.length>first+1 && origins.containsKey(arguments[first+1])) item.put("valueOrigin",origins.get(arguments[first+1]));
                            if (ref.getParameterTypes().size()>1) item.put("declaredValueType",ref.getParameterTypes().get(1).toString());
                        } else item.put("returnType",ref.getReturnType());
                        keys.add(item);
                    }
                }
                pending=object("type",ref.getReturnType(),"sourceMethod",call);
            } else if (instruction instanceof OneRegisterInstruction && (opcode.startsWith("CONST") || opcode.startsWith("NEW_INSTANCE") || opcode.startsWith("IGET") || opcode.startsWith("SGET"))) {
                int destination=((OneRegisterInstruction)instruction).getRegisterA(); strings.remove(destination);
                origins.remove(destination);
            }
            if (opcode.startsWith("IF_") || opcode.startsWith("GOTO") || opcode.contains("SWITCH") || opcode.startsWith("RETURN") || opcode.equals("THROW")) { strings.clear(); origins.clear(); pending=null; }
            address+=instruction.getCodeUnits();
        }
        List<String> parameters=new ArrayList<>(); for (Object p:method.getParameterTypes()) parameters.add(p.toString());
        return object("name",method.getName(),"descriptor",descriptor(method),"parameterTypes",parameters,"returnType",method.getReturnType(),"accessFlags",method.getAccessFlags(),"native",(method.getAccessFlags()&0x100)!=0,"static",(method.getAccessFlags()&8)!=0,"hasBytecode",implementation!=null,"jsonConfigKeys",keys,"routeFragments",routes,"invokeReferences",calls,"omittedStringLiteralCount",literalCount);
    }
    public static void main(String[] args) throws Exception {
        if (args.length<3) throw new IllegalArgumentException("APK output-json class-substring...");
        Path input=Path.of(args[0]), output=Path.of(args[1]);
        List<Object> classes=new ArrayList<>();
        try (ZipFile archive=new ZipFile(input.toFile())) {
            Enumeration<? extends ZipEntry> entries=archive.entries();
            while (entries.hasMoreElements()) {
                ZipEntry entry=entries.nextElement(); if (!entry.getName().endsWith(".dex")) continue;
                byte[] bytes; try (InputStream stream=archive.getInputStream(entry)) { bytes=stream.readAllBytes(); }
                DexBackedDexFile dex=new DexBackedDexFile(bytes,0);
                for (int index=0;index<dex.classCount;index++) {
                    ClassDef definition=(ClassDef)dex.classSection.get(index);
                    boolean wanted=false; String type=definition.getType();
                    for (int i=2;i<args.length;i++) if (type.toLowerCase(Locale.ROOT).contains(args[i].toLowerCase(Locale.ROOT))) wanted=true;
                    if (!wanted) continue;
                    List<Object> methods=new ArrayList<>();
                    for (Object raw : definition.getDirectMethods()) methods.add(method((Method)raw));
                    for (Object raw : definition.getVirtualMethods()) methods.add(method((Method)raw));
                    List<Object> fields=new ArrayList<>();
                    for (Object raw : definition.getStaticFields()) { Field f=(Field)raw; fields.add(object("name",f.getName(),"type",f.getType(),"accessFlags",f.getAccessFlags())); }
                    for (Object raw : definition.getInstanceFields()) { Field f=(Field)raw; fields.add(object("name",f.getName(),"type",f.getType(),"accessFlags",f.getAccessFlags())); }
                    classes.add(object("dex",entry.getName(),"type",type,"superclass",definition.getSuperclass(),"fields",fields,"methods",methods));
                }
            }
        }
        Files.createDirectories(output.toAbsolutePath().getParent());
        Map<String,Object> report=object("schemaVersion",1,"kind","seraph-android-sdk-static-declarations","classCount",classes.size(),"classes",classes,"encodedFieldValuesRead",false,"arbitraryStringLiteralsRecorded",false,"runtimeRequestsObserved",false,"controlFlowCompletenessClaimed",false);
        Files.writeString(output,json(report)+"\n",StandardCharsets.UTF_8);
        System.out.println("selected_classes="+classes.size()+" report="+output.toAbsolutePath());
    }
}
