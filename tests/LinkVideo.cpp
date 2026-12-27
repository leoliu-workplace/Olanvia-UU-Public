// Standalone D3D11 test generator. No WGC, desktop handles or input APIs.
// Keep commands and the output header compatible with the production helper.
#include "../native/windows/encoder.h"
#include <array>

using namespace olanvia;
namespace {
constexpr int width=1554,height=1080;
void writePipe(const void* data,DWORD size) {
    auto p=static_cast<const uint8_t*>(data);
    while(size) {
        DWORD n{};
        if(!WriteFile(GetStdHandle(STD_OUTPUT_HANDLE),p,size,&n,nullptr)||!n)
            throw std::runtime_error("test pipe closed");
        size-=n;p+=n;
    }
}
bool pollPipe(bool& idr,int& rate,unsigned& marker) {
    const auto input=GetStdHandle(STD_INPUT_HANDLE);
    DWORD waiting{};
    if(!PeekNamedPipe(input,nullptr,0,nullptr,&waiting,nullptr)) return false;
    if(!waiting) return true;
    uint8_t buf[32]{};
    DWORD n{};
    if(!ReadFile(input,buf,std::min<DWORD>(waiting,sizeof(buf)),&n,nullptr)) return false;
    for(DWORD i=0;i<n;i++){
        if(!buf[i]) idr=true;
        else if(buf[i]>=2 && buf[i]<=12) rate=buf[i];
        else if(buf[i]==224 || buf[i]==225) marker=buf[i];
    }
    return true;
}
auto texture(Device& d,int phase) {
    auto t=d.texture(width,height,DXGI_FORMAT_B8G8R8A8_UNORM,D3D11_BIND_RENDER_TARGET);
    std::vector<uint32_t> pixels(width*height);
    uint32_t noise=315+phase;
    wchar_t enabled[2]{};
    const bool clarity=GetEnvironmentVariableW(L"OLANVIA_LAB_CLARITY",enabled,2)==1 && enabled[0]=='1';
    for(int y=0;y<height;y++) for(int x=0;x<width;x++){
        const bool bar=(x+phase*17)%340<51;
        int v=36+((y/39+x/178)%2)*20+int(bar)*120;
        if(x>=122 && x<803 && y>=340 && y<561){
            noise=noise*1664525u+1013904223u;
            v=64+(noise>>25);
        }
        // Synthetic moving 2 px strokes on the 720-line output grid.
        if(clarity && x>=1050 && x<1350 && y>=750 && y<834)
            v=((x/3+phase)&1)?224:32;
        pixels[y*width+x]=0xff000000u+0x010101u*v;
    }
    d.context->UpdateSubresource(t.get(),0,nullptr,pixels.data(),width*4,0);
    return t;
}
void generate(int w,int h,int rate) {
    Device d;
    Scaler scale(d,width,height,w,h,60);
    Encoder enc(d,w,h,60,rate);
    std::array<com_ptr<ID3D11Texture2D>,8> patterns;
    for(unsigned i=0;i<patterns.size();++i) patterns[i]=texture(d,i);
    winrt::handle timer{CreateWaitableTimerExW(nullptr,nullptr,CREATE_WAITABLE_TIMER_HIGH_RESOLUTION,
        TIMER_MODIFY_STATE|SYNCHRONIZE)};
    const auto start=now100ns();
    auto lastKey=start-30000000LL,lastChange=start-10000000LL;
    bool request=false;
    int requested=rate;
    unsigned marker{};
    std::array<unsigned,8> previous{};
    std::array<uint32_t,96*96> patch{};
    const D3D11_BOX box{0,0,0,96,96,1};
    for(unsigned i=0;pollPipe(request,requested,marker);i++){
        auto due=start+int64_t(i)*10000000/60;
        auto now=now100ns();
        if(now<due){
            LARGE_INTEGER wait{};wait.QuadPart=now-due;
            if(timer && SetWaitableTimer(timer.get(),&wait,0,nullptr,nullptr,FALSE)) WaitForSingleObject(timer.get(),40);
            else Sleep(static_cast<DWORD>((due-now)/10000));
        }
        now=now100ns();
        if(enc.rateChangeDue(requested,now-lastChange)) {
            lastChange=now;
            if(enc.changeRate(requested)) request=true;
            requested=enc.currentRate;
        }
        bool key=!i || now-lastKey>=30000000 || (request && now-lastKey>=1800000);
        auto pts=uint32_t((now-start)*9/1000);
        const auto idx=i%patterns.size();
        if(marker && previous[idx]!=marker){
            patch.fill(marker==224 ? 0xff000000u : 0xffffffffu);
            d.context->UpdateSubresource(patterns[idx].get(),0,&box,patch.data(),96*4,0);
            previous[idx]=marker;
        }
        scale.convert(patterns[idx].get());
        auto packet=enc.encode(scale.latest(),pts,key);
        if(packet.key){lastKey=now; request=false;}
        const uint32_t head[7]={packet.length,pts,uint32_t((now100ns()-now)/10),0,
            uint32_t(enc.currentRate),2u+uint32_t(packet.key),0};
        writePipe(head,sizeof(head));
        writePipe(packet.data,packet.length);
    }
}
}
int wmain(int argc,wchar_t** argv) {
    if(argc!=13 || wcscmp(argv[1],L"--synthetic-link") || wcscmp(argv[2],L"link") ||
       GetFileType(GetStdHandle(STD_INPUT_HANDLE))!=FILE_TYPE_PIPE ||
       GetFileType(GetStdHandle(STD_OUTPUT_HANDLE))!=FILE_TYPE_PIPE) return 2;
    try {
        SetDefaultDllDirectories(LOAD_LIBRARY_SEARCH_SYSTEM32);
        winrt::init_apartment(winrt::apartment_type::multi_threaded);
        const int rate=_wtoi(argv[11]);
        if(!wcscmp(argv[9],L"1080") && (rate==12 || rate==8 || rate==6)) generate(1554,1080,rate);
        else if(!wcscmp(argv[9],L"720") && rate>=2 && rate<=5) generate(1036,720,rate);
        else return 2;
        return 0;
    } catch(const std::exception& e){fprintf(stderr,"Synthetic QSV: %s\n",e.what());}
    catch(...){fprintf(stderr,"Synthetic QSV device error\n");}
    return 1;
}
