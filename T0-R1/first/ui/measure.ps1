param([Parameter(Mandatory)][string]$Bin, [switch]$CycleOnly)
$ErrorActionPreference='Stop'
$binPath=(Resolve-Path -LiteralPath $Bin).Path
$modes=if ($CycleOnly){'cycle'}else{'cycle','idle','idle','idle','idle','idle','one','twenty','table'}
foreach($mode in $modes){
  $info=[Diagnostics.ProcessStartInfo]::new($binPath,"-mode $mode")
  $info.UseShellExecute=$false
  $info.RedirectStandardError=$true
  $info.CreateNoWindow=$true
  $clock=[Diagnostics.Stopwatch]::StartNew()
  $p=[Diagnostics.Process]::Start($info)
  try{
    $read=$p.StandardError.ReadLineAsync()
    $baseline=$null
    while(!$p.HasExited -and $clock.ElapsedMilliseconds -lt 20000){
      while($read.IsCompleted -and $null -ne $read.Result){
        $line=$read.Result
        if($line -match 'FRAME'){"first_frame_observed_ms=$($clock.ElapsedMilliseconds)"}
        $line
        $read=$p.StandardError.ReadLineAsync()
      }
      if($p.HasExited){break}
      $p.Refresh()
      $ms=$clock.ElapsedMilliseconds
      if($ms -ge 1500 -and !$baseline){$baseline=@($ms,$p.TotalProcessorTime.TotalMilliseconds)}
      if($baseline -and $ms -ge 5000){
        $cpu=100*($p.TotalProcessorTime.TotalMilliseconds-$baseline[1])/($ms-$baseline[0])
        "mode=$mode t_ms=$ms ws_bytes=$($p.WorkingSet64) peak_bytes=$($p.PeakWorkingSet64) cpu_from_ms=$($baseline[0]) one_core_pct=$([math]::Round($cpu,3)) handles=$($p.HandleCount)"
        $baseline=$null
        if($mode -ne 'cycle'){ $null=$p.CloseMainWindow() }
        break
      }
      Start-Sleep -Milliseconds 10
    }
    if(!$p.WaitForExit(12000)){throw 'probe timed out'}
    $read.Result
    $p.StandardError.ReadToEnd()
    "mode=$mode exit=$($p.ExitCode)"
    if($p.ExitCode){throw 'probe failed'}
  }finally{
    if(!$p.HasExited){$p.Kill();$p.WaitForExit()}
    $p.Dispose()
  }
}
