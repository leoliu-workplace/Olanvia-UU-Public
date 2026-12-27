param([string]$Output = 'dist/OlanviaCapture.exe', [switch]$FetchHeaders, [switch]$SyntheticLink)
$ErrorActionPreference='Stop'
Set-Location (Split-Path -Parent (Split-Path -Parent $PSScriptRoot))
$vpl=Join-Path $PWD '.tools/libvpl-2.14'
# Pin the public interface headers. No downloaded DLLs, compiled Intel samples,
# installers, driver changes, global environment changes or elevation.
$revision='025d43d086a3e663184cb49febe86152bf05409f'
if($FetchHeaders -and !(Test-Path -LiteralPath $vpl)){
    git clone -q --depth 1 --branch v2.14.0 --filter=blob:none --sparse https://github.com/intel/libvpl.git $vpl
    if($LASTEXITCODE){throw 'Cannot fetch oneVPL headers'}
    git -C $vpl sparse-checkout set api/vpl
    if($LASTEXITCODE){throw 'Cannot check out oneVPL headers'}
}
if(!(Test-Path -LiteralPath "$vpl/api/vpl/mfx.h")){throw 'Run native/windows/build.ps1 -FetchHeaders first.'}
if((git -C $vpl rev-parse HEAD) -ne $revision){throw 'Unexpected oneVPL header version'}
git -C $vpl diff --quiet HEAD -- api/vpl
if($LASTEXITCODE){throw 'Modified oneVPL headers'}
$vswhere=Join-Path ([Environment]::GetFolderPath('ProgramFilesX86')) 'Microsoft Visual Studio/Installer/vswhere.exe'
$vs=& $vswhere -latest -products '*' -requires Microsoft.VisualStudio.Component.VC.Tools.x86.x64 -property installationPath
if(!$vs){throw 'Visual Studio C++ x64 tools and Windows 11 SDK required.'}
$envBat=Join-Path $vs 'VC\Auxiliary\Build\vcvars64.bat'
$environment=& "$env:WINDIR\System32\cmd.exe" /d /c "call ""$envBat"" >nul && set"
if($LASTEXITCODE){throw 'Could not locate x64 build environment'}
$obj=New-Item -ItemType Directory -Force '.tools/capture-obj'
$source='native/windows/capture.cpp'
$object='capture.obj'
if($SyntheticLink){
    $Output='tests/output/SyntheticQSV.exe'
    $source='tests/LinkVideo.cpp'
    $object='SyntheticQSV.obj'
}
$dest=[IO.Path]::GetFullPath($Output,$PWD.Path)
New-Item -ItemType Directory -Force (Split-Path -Parent $dest)|Out-Null
$original=@{}
try{
    foreach($entry in $environment){
        if($entry -match '^(PATH|INCLUDE|LIB|LIBPATH|WindowsSdkDir|WindowsSDKVersion|VCToolsInstallDir)=(.*)$'){
            $name=$Matches[1]
            $original[$name]=[Environment]::GetEnvironmentVariable($name)
            [Environment]::SetEnvironmentVariable($name,$Matches[2])
        }
    }
    # Keep local source and SDK paths out of the distributed WinRT helper.
    & cl.exe /nologo /utf-8 /EHsc /O2 /MT /std:c++20 /permissive- /Zc:__cplusplus /W4 /guard:cf /DUNICODE /D_UNICODE /DNOMINMAX /DWIN32_LEAN_AND_MEAN /DWINRT_NO_SOURCE_LOCATION "/I$vpl/api" "/Fo$obj\$object" "/Fe$dest" $source /link /DYNAMICBASE /NXCOMPAT /HIGHENTROPYVA /guard:cf d3d11.lib dxgi.lib windowsapp.lib user32.lib
    if($LASTEXITCODE){throw 'Native capture build failed'}
    Copy-Item -LiteralPath "$vpl/LICENSE" -Destination (Join-Path (Split-Path -Parent $dest) 'Intel-oneVPL-LICENSE.txt') -Force
}finally{
    foreach($name in $original.Keys){[Environment]::SetEnvironmentVariable($name,$original[$name])}
}
