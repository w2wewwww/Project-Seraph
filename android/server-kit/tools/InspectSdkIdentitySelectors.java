import java.nio.file.*;
import java.util.*;
import java.util.zip.*;
import com.android.tools.smali.dexlib2.dexbacked.DexBackedDexFile;
import com.android.tools.smali.dexlib2.dexbacked.reference.DexBackedStringReference;
import com.android.tools.smali.dexlib2.iface.*;
import com.android.tools.smali.dexlib2.iface.instruction.*;
import com.android.tools.smali.dexlib2.iface.reference.*;

// Fixed public domain return literals and identity-control reference metadata only.
// No encoded field values, arbitrary literals, or installed data are emitted.
public final class InspectSdkIdentitySelectors {
  public static void main(String[] args) throws Exception {
    List<String> domains=new ArrayList<>();
    List<String> writes=new ArrayList<>(), resets=new ArrayList<>();
    try (ZipFile apk=new ZipFile(args[0])) {
      var entries=apk.entries();
      while(entries.hasMoreElements()) {
        var entry=entries.nextElement();
        if(!entry.getName().endsWith(".dex")) continue;
        var dex=new DexBackedDexFile(apk.getInputStream(entry).readAllBytes(),0);
        for(int i=0;i<dex.classCount;i++) {
          ClassDef owner=(ClassDef)dex.classSection.get(i);
          if(!owner.getType().startsWith("Lnet/gree/gamelib/")) continue;
          List<Object> methods=new ArrayList<>();
          for(Object m:owner.getDirectMethods()) methods.add(m);
          for(Object m:owner.getVirtualMethods()) methods.add(m);
          for(Object raw:methods) {
            Method m=(Method)raw;
            if(m.getImplementation()==null) continue;
            String sig=m.getName()+"("+String.join("",m.getParameterTypes())+")"+m.getReturnType();
            boolean domain=owner.getType().equals("Lnet/gree/gamelib/payment/internal/r0;") && sig.equals("getDomain(Ljava/lang/String;)Ljava/lang/String;");
            String lastLiteral=null; int lastRegister=-1,address=0;
            for(Object ri:m.getImplementation().getInstructions()) {
              Instruction ins=(Instruction)ri;
              if(domain && ins.getOpcode().name().startsWith("CONST_STRING") && ins instanceof ReferenceInstruction r && r.getReference() instanceof DexBackedStringReference s) {
                lastLiteral=s.getString(); lastRegister=((OneRegisterInstruction)ins).getRegisterA();
              }
              if(domain && ins.getOpcode().name().equals("RETURN_OBJECT")) {
                if(lastLiteral==null || ((OneRegisterInstruction)ins).getRegisterA()!=lastRegister || !lastLiteral.matches("[A-Za-z][A-Za-z0-9_.-]{0,127}")) throw new IllegalArgumentException("Unexpected fixed domain return");
                domains.add(lastLiteral);
              }
              if(ins instanceof ReferenceInstruction r) {
                if(ins.getOpcode().name().equals("IPUT_BOOLEAN") && r.getReference() instanceof FieldReference f && f.getDefiningClass().equals("Lnet/gree/gamelib/core/Core;") && f.getName().equals("e") && f.getType().equals("Z")) writes.add(owner.getType()+"->"+sig+" @"+address);
                if(r.getReference() instanceof MethodReference callee && callee.getName().equals("resetAuthorization")) resets.add(owner.getType()+"->"+sig+" @"+address+" -> "+callee.getDefiningClass());
              }
              address+=ins.getCodeUnits();
            }
          }
        }
      }
    }
    if(domains.size()!=2 || new HashSet<>(domains).size()!=2) throw new IllegalArgumentException("Fixed domain shape changed");
    Files.write(Path.of(args[1]),domains);
    System.out.println("domainChoiceCount="+domains.size()+" domainValuesReadOut=false");
    for(String write:writes) System.out.println("coreTemporaryFlagWrite "+write);
    for(String reset:resets) System.out.println("resetReference "+reset);
  }
}
