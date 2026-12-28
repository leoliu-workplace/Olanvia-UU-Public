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
auto texture(Device& d,int phase,int iw=width,int ih=height) {
    auto t=d.texture(iw,ih,DXGI_FORMAT_B8G8R8A8_UNORM,D3D11_BIND_RENDER_TARGET);
    std::vector<uint32_t> pixels(iw*ih);
    uint32_t noise=315+phase;
    wchar_t enabled[2]{};
    const bool clarity=GetEnvironmentVariableW(L"OLANVIA_LAB_CLARITY",enabled,2)==1 && enabled[0]=='1';
    for(int y=0;y<ih;y++) for(int x=0;x<iw;x++){
        const bool bar=(x+phase*17)%340<51;
        int v=36+((y/39+x/178)%2)*20+int(bar)*120;
        if(x>=122 && x<803 && y>=340 && y<561){
            noise=noise*1664525u+1013904223u;
            v=64+(noise>>25);
        }
        // Synthetic moving 2 px strokes on the 720-line output grid.
        if(clarity && x>=1050 && x<1350 && y>=750 && y<834)
            v=((x/3+phase)&1)?224:32;
        pixels[y*iw+x]=0xff000000u+0x010101u*v;
    }
    d.context->UpdateSubresource(t.get(),0,nullptr,pixels.data(),iw*4,0);
    return t;
}
// Run the same D3D11 conversion and encoder synchronously without pacing,
// capture, a network, or a player. This measures the cost of producing a
// picture, not the FPS a browser can display. No bitstream is persisted.
void measureBudget(int iw,int ih,int w,int h,int fps,int rate) {
    Device d;
    Scaler scale(d,iw,ih,w,h,fps);
    Encoder enc(d,w,h,fps,rate);
    std::array<com_ptr<ID3D11Texture2D>,4> scene;
    for(unsigned i=0;i<scene.size();i++) scene[i]=texture(d,i,iw,ih);
    constexpr int warmup=16,n=200;
    std::array<int64_t,n> costs{};
    int late=0;
    uint64_t bytes=0;
    int64_t total=0;
    for(int i=0;i<warmup+n;i++){
        const auto t=now100ns();
        scale.convert(scene[i%scene.size()].get());
        auto frame=enc.encode(scale.latest(),uint64_t(i)*90000/fps,i==0||i==warmup+n/2);
        const auto elapsed=now100ns()-t;
        if(!frame.length || (i==0 && !frame.key)) throw std::runtime_error("incomplete budget sample");
        if(i<warmup) continue;
        costs[i-warmup]=elapsed;
        bytes+=frame.length;
        total+=elapsed;
        late+=elapsed*fps>10000000;
    }
    std::sort(costs.begin(),costs.end());
    printf("{\"w\":%d,\"h\":%d,\"fps\":%d,\"rate\":%d,\"frames\":%d,\"late\":%d,"
           "\"p50Ms\":%.3f,\"p95Ms\":%.3f,\"peakMs\":%.3f,\"msPerPicture\":%.3f,\"bytes\":%llu}\n",
           w,h,fps,rate,n,late,costs[n/2-1]/10000.,costs[n*95/100-1]/10000.,
           costs.back()/10000.,double(total)/n/10000.,static_cast<unsigned long long>(bytes));
}
void budgets() {
    measureBudget(1920,1080,1280,720,60,3);
    measureBudget(2360,1640,1554,1080,60,12);
    measureBudget(2560,1600,1728,1080,120,24);
    measureBudget(2560,1600,1728,1080,144,30);
    measureBudget(3840,2160,3840,2160,60,42);
}
void generate(int w,int h,int rate,int fps) {
    Device d;
    Scaler scale(d,width,height,w,h,fps);
    Encoder enc(d,w,h,fps,rate);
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
        auto due=start+int64_t(i)*10000000/fps;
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
    const bool budget=argc==2 && !wcscmp(argv[1],L"--budget");
    if(!budget && (argc!=13 || wcscmp(argv[1],L"--synthetic-link") || wcscmp(argv[2],L"link") ||
       GetFileType(GetStdHandle(STD_INPUT_HANDLE))!=FILE_TYPE_PIPE ||
       GetFileType(GetStdHandle(STD_OUTPUT_HANDLE))!=FILE_TYPE_PIPE)) return 2;
    try {
        SetDefaultDllDirectories(LOAD_LIBRARY_SEARCH_SYSTEM32);
        winrt::init_apartment(winrt::apartment_type::multi_threaded);
        if(budget){budgets();return 0;}
        const int rate=_wtoi(argv[11]),fps=_wtoi(argv[10]);
        const bool fast=(fps==120 && rate==24) || (fps==144 && rate==30);
        if(!wcscmp(argv[9],L"1080") && (fast || (fps==60 && (rate==12 || rate==8 || rate==6))))
            generate(1554,1080,rate,fps);
        else if(!wcscmp(argv[9],L"720") && fps==60 && rate>=2 && rate<=5) generate(1036,720,rate,fps);
        else return 2;
        return 0;
    } catch(const std::exception& e){fprintf(stderr,"Synthetic QSV: %s\n",e.what());}
    catch(...){fprintf(stderr,"Synthetic QSV device error\n");}
    return 1;
}
