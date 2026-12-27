#Requires -Version 5.1
[CmdletBinding()]
param(
  [ValidateSet('Check','Build','Install','Verify')][string]$Action='Check',
  [switch]$AutoStart,
  [switch]$NativeCapture,
  [string]$MacUser,
  [string]$MacIP
)
$ErrorActionPreference='Stop'
$root=Split-Path -Parent $PSScriptRoot
$dist=Join-Path $root 'dist'
$helper=Join-Path $dist 'OlanviaSetup.exe'
$program=Join-Path $dist 'Olanvia.exe'
$dest=Join-Path $env:LOCALAPPDATA 'Olanvia'
$exe=Join-Path $dest 'Olanvia.exe'
$fromSource=Test-Path -LiteralPath (Join-Path $root 'go.mod') -PathType Leaf
if (![Environment]::Is64BitOperatingSystem -or $env:OS -ne 'Windows_NT') { throw 'Requires Windows x64.' }
if ($MacIP -and !$MacUser) { throw 'Use -MacUser with -MacIP.' }
function Invoke-OlanviaInstaller([string]$Mode) {
  $options=@('-action',$Mode)
  if($MacUser){$options+=@('-mac-user',$MacUser)}
  if($MacIP){$options+=@('-mac-ip',$MacIP)}
  if($fromSource -and $Mode -eq 'check'){
    & go run -mod=readonly -buildvcs=false ./cmd/olanvia-setup @options
  } elseif($fromSource -and $Mode -eq 'verify'){
    & go run -mod=readonly -buildvcs=false ./cmd/olanvia-setup @options
  } else {
    if(!(Test-Path -LiteralPath $helper -PathType Leaf)){throw 'Missing OlanviaSetup.exe. Extract the complete release.'}
    & $helper @options
  }
  if($LASTEXITCODE){throw "Olanvia $Mode failed. See the preceding message."}
}
function Build-OlanviaDesktop {
  if(!$fromSource){throw 'Build requires the source checkout.'}
  New-Item -Type Directory -Force -Path $dist | Out-Null
  & go test -mod=readonly ./...
  if($LASTEXITCODE){throw 'Go tests failed.'}
  & go build -mod=readonly -trimpath -buildvcs=false -ldflags '-s -w' -o $helper ./cmd/olanvia-setup
  if($LASTEXITCODE){throw 'Setup build failed.'}
  & go build -mod=readonly -trimpath -buildvcs=false -ldflags '-s -w -H=windowsgui' -o $program .
  if($LASTEXITCODE){throw 'Desktop build failed.'}
  if($NativeCapture){
    if($PSVersionTable.PSVersion.Major -lt 7){throw 'Optional native capture build requires PowerShell 7.'}
    & "$root/native/windows/build.ps1" -FetchHeaders
    if($LASTEXITCODE){throw 'Optional native capture build failed.'}
  }
}
function Get-OlanviaEncoder {
  $file=Join-Path $dest 'ffmpeg.exe'
  if(!(Test-Path -LiteralPath $file -PathType Leaf)){
    $ff=Get-Command ffmpeg.exe -CommandType Application -ErrorAction SilentlyContinue | Select-Object -First 1
    if(!$ff){throw 'Install FFmpeg with libx264 and gdigrab, reopen the terminal and run Check. https://ffmpeg.org/download.html'}
    $file=$ff.Source
  }
  $encoders= & $file -hide_banner -encoders 2>$null
  if($LASTEXITCODE -or !($encoders -match '\blibx264\b')){throw 'Need FFmpeg with libx264.'}
  $devices= & $file -hide_banner -devices 2>$null
  if($LASTEXITCODE -or !($devices -match '\bgdigrab\b')){throw 'Need FFmpeg with gdigrab.'}
  return $file
}
function Assert-OlanviaPortsFree {
  $listeners=[Net.NetworkInformation.IPGlobalProperties]::GetIPGlobalProperties().GetActiveTcpListeners()
  if($listeners | Where-Object {$_.Port -in 9461,9462 -and $_.Address.ToString() -in '127.0.0.1','0.0.0.0','::'}){
    throw 'Local ports 9461/9462 are in use. Disconnect sessions and quit Olanvia from the tray before updating. No process was stopped.'
  }
}
Push-Location $root
try {
  if($fromSource -and !(Get-Command go -CommandType Application -ErrorAction SilentlyContinue)){throw 'Install Go 1.27.5+ from https://go.dev/dl/ or use the Windows release.'}
  if($Action -eq 'Build'){Build-OlanviaDesktop;return}
  if($Action -eq 'Verify'){Invoke-OlanviaInstaller 'verify';return}
  if(!$fromSource -and !(Test-Path -LiteralPath $program -PathType Leaf)){throw 'Extract the complete Windows package first.'}
  Invoke-OlanviaInstaller 'check'
  $ffmpeg=Get-OlanviaEncoder
  if($MacUser -and !(Get-Command ssh.exe -CommandType Application -ErrorAction SilentlyContinue)){throw 'Optional two-host deployment requires OpenSSH.'}
  Write-Output 'Windows prerequisites OK. No installation changes in Check mode.'
  if($Action -eq 'Check'){return}
  if($fromSource){Build-OlanviaDesktop}
  Assert-OlanviaPortsFree
  if(Get-Process -Name Olanvia -ErrorAction SilentlyContinue|Where-Object Path -eq $exe){throw 'Quit the existing instance before installation.'}
  if(Test-Path -LiteralPath $dest){
    if((Get-Item -LiteralPath $dest -Force).Attributes -band [IO.FileAttributes]::ReparsePoint){throw 'Refusing linked install directory.'}
  }
  $copies=@{ 'Olanvia.exe'=$program }
  if($ffmpeg -ne (Join-Path $dest 'ffmpeg.exe')){$copies['ffmpeg.exe']=$ffmpeg}
  if($NativeCapture -or (!$fromSource -and (Test-Path -LiteralPath "$dist/OlanviaCapture.exe"))){
    $copies['OlanviaCapture.exe']=Join-Path $dist 'OlanviaCapture.exe'
    $copies['Intel-oneVPL-LICENSE.txt']=Join-Path $dist 'Intel-oneVPL-LICENSE.txt'
  }
  Invoke-OlanviaInstaller 'init'
  New-Item -Type Directory -Force -Path $dest|Out-Null
  $backup=Join-Path $dest ('Backups\'+[guid]::NewGuid().ToString('N'))
  New-Item -Type Directory -Path $backup -Force|Out-Null
  $done=@()
  try{
    foreach($name in $copies.Keys){
      $target=Join-Path $dest $name
      $candidate=Join-Path $backup ($name+'.pending')
      Copy-Item -LiteralPath $copies[$name] -Destination $candidate
      if((Get-FileHash -LiteralPath $candidate).Hash -ne (Get-FileHash -LiteralPath $copies[$name]).Hash){throw "File verification failed: $name"}
      if(Test-Path -LiteralPath $target){
        if((Get-Item -LiteralPath $target -Force).Attributes -band [IO.FileAttributes]::ReparsePoint){throw 'Refusing linked application file.'}
        Copy-Item -LiteralPath $target -Destination (Join-Path $backup $name)
      }
      $done+=$name
      Move-Item -LiteralPath $candidate -Destination $target -Force
    }
    Assert-OlanviaPortsFree
    $child=Start-Process -FilePath $exe -ArgumentList '--background' -WindowStyle Hidden -PassThru
    $ready=$false
    for($i=0;$i -lt 20;$i++){
      Start-Sleep -Milliseconds 350
      if($child.HasExited){break}
      try{
        $probe=Invoke-RestMethod -Method Post -Uri 'http://127.0.0.1:9462/api' -ContentType 'application/json' -Headers @{Origin='http://127.0.0.1:9462'} -Body '{"Action":"list"}' -TimeoutSec 6
        if($probe.Local -and $probe.Self -eq 'win' -and !$child.HasExited){$ready=$true;break}
      }catch{}
    }
    if(!$ready){throw 'Desktop startup failed.'}
    Invoke-OlanviaInstaller 'serve'
  }catch{
    if($child -and !$child.HasExited){Stop-Process -InputObject $child; [void]$child.WaitForExit(5000)}
    foreach($name in $done){
      $target=Join-Path $dest $name
      $saved=Join-Path $backup $name
      if(Test-Path -LiteralPath $saved){Copy-Item -LiteralPath $saved -Destination $target -Force}
      elseif(Test-Path -LiteralPath $target){Move-Item -LiteralPath $target -Destination (Join-Path $backup ($name+'.failed'))}
    }
    throw
  }
  $folders=@('Programs')
  if($AutoStart){$folders+='Startup'}
  $shell=New-Object -ComObject WScript.Shell
  foreach($folder in $folders){
    $lnk=$shell.CreateShortcut((Join-Path ([Environment]::GetFolderPath($folder)) 'Olanvia UU.lnk'))
    $lnk.TargetPath=$exe
    $lnk.WorkingDirectory=$dest
    if($folder -eq 'Startup'){$lnk.Arguments='--background'}
    $lnk.Save()
  }
  Write-Output 'Installed. Open Olanvia UU from Start or the system tray, then run Verify.'
} finally {Pop-Location}
