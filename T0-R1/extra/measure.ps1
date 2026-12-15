param([Parameter(Mandatory)][string]$Bin,[Parameter(Mandatory)][string]$Net,[string[]]$Modes=@('vim','cycle','stable'))
$ErrorActionPreference='Stop'
foreach($mode in $Modes){
 $info=[Diagnostics.ProcessStartInfo]::new($Bin,"-mode $mode")
 $info.UseShellExecute=$false
 $info.CreateNoWindow=$true
 $info.RedirectStandardError=$true
 $watch=[Diagnostics.Stopwatch]::StartNew()
 $p=[Diagnostics.Process]::Start($info)
 $reader=$p.StandardError.ReadLineAsync()
 $samples=0
 $other=$null
 try{
  while(!$p.HasExited -and $watch.Elapsed.TotalSeconds -lt 90){
    while($reader.IsCompleted -and $null -ne $reader.Result){
     $line=$reader.Result
     if($line -match 'FRAME'){"frame_callback_observed_ms=$($watch.ElapsedMilliseconds)"}
     $line
     $reader=$p.StandardError.ReadLineAsync()
    }
    if($p.HasExited){break}
    $p.Refresh()
    $ms=$watch.ElapsedMilliseconds
    if($mode -eq 'cycle' -and !$other -and $ms -ge 4500){
      $q=[Diagnostics.ProcessStartInfo]::new($Net,'-test.run=^TestV15$ -test.count=12 -test.timeout=90s')
      $q.UseShellExecute=$false
      $q.CreateNoWindow=$true
      $q.RedirectStandardOutput=$true
      $other=[Diagnostics.Process]::Start($q)
      $readNet=$other.StandardOutput.ReadToEndAsync()
      "SFTP begin_ms=$ms"
    }
    if($other -and $other.HasExited -and !$observed){$observed=$true;"SFTP end_seen_ms=$ms"}
    if($ms -ge $samples*1000){
      "t_ms=$ms ws=$($p.WorkingSet64) cpu_ms=$($p.TotalProcessorTime.TotalMilliseconds) handles=$($p.HandleCount)"
      if($samples -eq 5){
        $start=$ms;$cpu=$p.TotalProcessorTime.TotalMilliseconds
        $p.Modules | Where-Object {$_.ModuleName -like '*ghostty*'} |ForEach-Object {"loaded=$($_.ModuleName)"}
      }
      if($samples -eq 66){
        "stable_ms=$($ms-$start) one_core_pct=$([math]::Round(100*($p.TotalProcessorTime.TotalMilliseconds-$cpu)/($ms-$start),4))"
      }
      $samples++
    }
    Start-Sleep -Milliseconds 20
  }
  if(!$p.WaitForExit(5000)){throw 'timeout'}
  $reader.Result
  $p.StandardError.ReadToEnd()
  "mode=$mode exit=$($p.ExitCode)"
  if($other){$other.WaitForExit();$readNet.Result;"SFTP exit=$($other.ExitCode)"}
 }finally{
  foreach($proc in $p,$other){if($proc){if(!$proc.HasExited){$proc.Kill();$proc.WaitForExit()};$proc.Dispose()}}
 }
}
