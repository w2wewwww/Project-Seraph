#pragma once
#include <cstdint>
#include <cstring>
#include <stdexcept>
#include <string>

namespace helper {
// ELF64 public symbol records. Kept platform independent so malformed dynamic
// tables and hash boundaries can be exercised by the host fixture.
struct ElfDynamic { std::int64_t tag; std::uint64_t value; };
struct ElfSymbol { std::uint32_t name; std::uint8_t info, other; std::uint16_t section; std::uint64_t value, size; };
static_assert(sizeof(ElfDynamic)==16 && sizeof(ElfSymbol)==24);

template<class Reader, class Bounds> class ElfSymbols {
    std::uintptr_t base_, symbols_=0, strings_=0;
    std::size_t strings_size_=0, count_=0;
    Reader read_; Bounds bounds_;
    static constexpr std::size_t limit=2000000;
    template<class Value> Value value(std::uintptr_t address) const {
        Value result{};
        if(!bounds_(address,sizeof(result),false) || !read_(address,&result,sizeof(result)))
            throw std::runtime_error("ELF 导出表读取越过当前模块的可读映射");
        return result;
    }
    std::uintptr_t pointer(std::uint64_t raw) const {
        if(raw<=UINTPTR_MAX && bounds_(static_cast<std::uintptr_t>(raw),1,false))return static_cast<std::uintptr_t>(raw);
        if(raw<=UINTPTR_MAX-base_ && bounds_(base_+static_cast<std::uintptr_t>(raw),1,false))return base_+static_cast<std::uintptr_t>(raw);
        throw std::runtime_error("ELF 动态指针不属于当前模块");
    }
    std::size_t gnu_count(std::uintptr_t hash) const {
        if(!bounds_(hash,16,false))throw std::runtime_error("ELF GNU hash 头不在可读映射内");
        const auto buckets=value<std::uint32_t>(hash), first=value<std::uint32_t>(hash+4), bloom=value<std::uint32_t>(hash+8);
        if(!buckets || buckets>limit || !bloom || bloom>limit || first>limit)
            throw std::runtime_error("ELF GNU hash 头超出边界");
        const std::uint64_t offset=16ULL+8ULL*bloom, bytes=offset+4ULL*buckets;
        if(bytes>UINTPTR_MAX-hash || !bounds_(hash,static_cast<std::size_t>(bytes),false))
            throw std::runtime_error("ELF GNU hash buckets 越过可读映射");
        const auto bucket_address=hash+static_cast<std::uintptr_t>(offset), chains=hash+static_cast<std::uintptr_t>(bytes);
        std::uint32_t maximum=0;
        for(std::size_t index=0;index<buckets;++index){
            const auto entry=value<std::uint32_t>(bucket_address+index*4);
            if(entry && (entry<first || entry>=limit))throw std::runtime_error("ELF GNU hash bucket 索引无效");
            if(entry>maximum)maximum=entry;
        }
        if(!maximum)return first;
        for(std::size_t index=maximum;index<limit;++index){
            const std::uint64_t displacement=4ULL*(index-first);
            if(displacement>UINTPTR_MAX-chains)throw std::runtime_error("ELF GNU hash chain 地址溢出");
            if(value<std::uint32_t>(chains+static_cast<std::uintptr_t>(displacement))&1u)return index+1;
        }
        throw std::runtime_error("ELF GNU hash chain 缺少终止标记");
    }
public:
    ElfSymbols(std::uintptr_t base,std::uintptr_t dynamic,std::size_t bytes,Reader read,Bounds bounds)
        :base_(base),read_(read),bounds_(bounds) {
        if(!bytes || bytes%sizeof(ElfDynamic) || bytes>65536 || bytes>UINTPTR_MAX-dynamic || !bounds_(dynamic,bytes,false))
            throw std::runtime_error("ELF 动态段范围无效");
        std::uintptr_t hash=0,gnu=0;bool ended=false,entry_size=false;
        for(std::size_t index=0;index<bytes/sizeof(ElfDynamic);++index){
            const auto entry=value<ElfDynamic>(dynamic+index*sizeof(ElfDynamic));
            if(!entry.tag){ended=true;break;}
            if(entry.tag==4){if(hash)throw std::runtime_error("ELF hash 重复");hash=pointer(entry.value);}
            if(entry.tag==0x6ffffef5){if(gnu)throw std::runtime_error("ELF GNU hash 重复");gnu=pointer(entry.value);}
            if(entry.tag==5){if(strings_)throw std::runtime_error("ELF 字符串表重复");strings_=pointer(entry.value);}
            if(entry.tag==6){if(symbols_)throw std::runtime_error("ELF 符号表重复");symbols_=pointer(entry.value);}
            if(entry.tag==10){if(strings_size_ || !entry.value || entry.value>64*1024*1024)throw std::runtime_error("ELF 字符串表长度无效");strings_size_=static_cast<std::size_t>(entry.value);}
            if(entry.tag==11){if(entry_size || entry.value!=sizeof(ElfSymbol))throw std::runtime_error("ELF 符号结构大小无效");entry_size=true;}
        }
        if(!ended || !entry_size || !symbols_ || !strings_ || !strings_size_ || !bounds_(strings_,strings_size_,false))
            throw std::runtime_error("ELF 导出表缺少必要动态声明");
        if(hash){
            if(!bounds_(hash,8,false))throw std::runtime_error("ELF SysV hash 头不在可读映射内");
            const auto buckets=value<std::uint32_t>(hash), chains=value<std::uint32_t>(hash+4);
            const std::uint64_t bytes=8ULL+4ULL*buckets+4ULL*chains;
            if(!buckets || buckets>limit || !chains || chains>limit || !bounds_(hash,static_cast<std::size_t>(bytes),false))
                throw std::runtime_error("ELF SysV hash 越过边界");
            count_=chains;
        } else if(gnu)count_=gnu_count(gnu);
        if(!count_ || count_>limit || !bounds_(symbols_,count_*sizeof(ElfSymbol),false))
            throw std::runtime_error("ELF 符号表数量或映射无效");
    }
    std::uintptr_t function(const char* name) const {
        if(!name)throw std::runtime_error("ELF 导出名称为空");
        const auto length=std::strlen(name);
        if(!length || length>128)throw std::runtime_error("ELF 导出名称长度无效");
        std::uintptr_t found=0;
        for(std::size_t index=0;index<count_;++index){
            const auto symbol=value<ElfSymbol>(symbols_+index*sizeof(ElfSymbol));
            const auto binding=symbol.info>>4, visibility=symbol.other&3;
            if(!symbol.section || symbol.section>=0xff00 || (symbol.info&15)!=2 || (binding!=1 && binding!=2) ||
                    (visibility!=0 && visibility!=3) || symbol.name>=strings_size_ || length+1>strings_size_-symbol.name)continue;
            char candidate[129]{};
            if(!read_(strings_+symbol.name,candidate,length+1))throw std::runtime_error("ELF 导出名称读取失败");
            if(std::memcmp(candidate,name,length+1))continue;
            if(found || symbol.value>UINTPTR_MAX-base_)throw std::runtime_error("ELF 导出名称重复或地址溢出");
            const auto address=base_+static_cast<std::uintptr_t>(symbol.value);
            if((address&3) || !bounds_(address,4,true))throw std::runtime_error("ELF 函数导出不在 ARM64 可读执行段内");
            found=address;
        }
        return found;
    }
};
} // namespace helper
