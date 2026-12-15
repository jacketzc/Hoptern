param([Parameter(Mandatory)][string]$Out)
$ErrorActionPreference='Stop'
if(Test-Path -LiteralPath $Out){throw 'Choose a fresh directory'}
$null=New-Item -Type Directory -Path $Out
$Out=(Resolve-Path -LiteralPath $Out).Path
Copy-Item -Recurse -LiteralPath "$PSScriptRoot/../first/ui" -Destination "$Out/ui"
Copy-Item -Recurse -LiteralPath "$PSScriptRoot/../first/network/netprobe" -Destination "$Out/net"
Push-Location "$Out/ui"
try{
  $mod=go list -mod=readonly -m -f '{{.Dir}}' github.com/egoist/mygo
  if(!$mod){throw 'populate go module cache first'}
  $null=New-Item -Type Directory -Path ospty
  Copy-Item "$mod/plugins/terminal/internal/pty/pty*.go" -Exclude '*_test.go' -Destination ospty
  Copy-Item "$mod/LICENSE" -Destination ospty
  Copy-Item "$PSScriptRoot/r1.go" .
  function EditFixture([string]$file,[string]$find,[string]$sub){
    $p=(Resolve-Path -LiteralPath $file).Path
    $s=[IO.File]::ReadAllText($p).Replace([string][char]13,'')
    if(!$s.Contains($find)){throw "missing anchor in $file"}
    [IO.File]::WriteAllText($p,$s.Replace($find,$sub),[Text.UTF8Encoding]::new($false))
  }
  EditFixture echo.go 'wg.Go(func() { echo(ch, r) })' 'wg.Go(func() { if (*mode=="pty"||*mode=="vim") { runPTY(ch,r) } else { echo(ch,r) } })'
  EditFixture echo.go 'running = true' 'running = true
    if *mode=="manual" || *mode=="cycle" { wg.Go(func(){pulse(ch)}) }'
  EditFixture echo.go 'p := bytes.ReplaceAll(b[:n]' 'if *mode=="manual"{observe(b[:n])}
       p := bytes.ReplaceAll(b[:n]'
  EditFixture desktop.go '"manual": 20' '"manual": 20, "pty":1,"vim":1'
  EditFixture desktop.go 'cells := 0' 'cells := 0
  divider:=ui.NewSignal(float32(420))
  ui.Effect(func(){log.Printf("divider=%.0f",divider.Get())})'
  EditFixture desktop.go 'ui.Split(ui.NewSignal(float32(420))' 'ui.Split(divider'
  EditFixture desktop.go 'ui.Button("18pt").OnClick(func() { tabs[tab.Peek()].SetFont(terminal.Font{Size: 24}) })' 'for _,pt:=range []int{8,18,32}{ui.Button(fmt.Sprint(pt)).OnClick(func(){log.Printf("pt=%d",pt);tabs[tab.Peek()].SetFont(terminal.Font{Size:float32(pt)*4/3})})}'
  EditFixture desktop.go 'tab.Set((tab.Peek() + 1) % n)' 'tab.Set((tab.Peek() + 1) % n);log.Printf("tab=%d",tab.Peek()+1)'
  EditFixture desktop.go 'c.SetZoom(z)' 'c.SetZoom(z); log.Printf("zoomApplied=%.2f",c.Zoom())'
  EditFixture desktop.go 'theme.Set(ui.DarkTheme())' 'theme.Set(ui.DarkTheme());log.Print("theme=dark")'
  EditFixture desktop.go 'theme.Set(ui.LightTheme())' 'theme.Set(ui.LightTheme());log.Print("theme=light")'
  EditFixture desktop.go 'theme.Set(nil)' 'theme.Set(nil);log.Print("theme=inherit")'
  EditFixture desktop.go 'paths, e := d.Data.Files()' 'paths, e := d.Data.Files();verifyDrop(paths,c.Zoom())'
  EditFixture desktop.go 'ui.Button("Files").OnClick(toggle)' 'ui.Button("Files").OnClick(toggle)
    ui.Button("Filter").OnClick(func(){if len(data.Peek())==100000{data.Set(data.Peek()[90000:]);log.Print("filtered=10000")}})'
  EditFixture desktop.go 'cells++' 'cells++;if col==0 && (v=="item-090000" || v=="item-099999"){log.Printf("rendered=%s rows=%d",v,len(data.Peek()))}'
  EditFixture desktop.go 'if *mode == "manual" {' 'if (*mode=="pty"||*mode=="vim"){sizeCycle(c,win,tabs[0]);return}
  if *mode == "manual" {'
  EditFixture desktop.go 'c.After(5500*time.Millisecond, func() { files.Set(true) })' 'c.After(5300*time.Millisecond,func(){tabs[19].Close();tabs[0].Send([]byte("peerOK"))})
  c.After(5500*time.Millisecond,func(){ log.Printf("survivor=%t",strings.Contains(tabs[0].Text(),"peerOK"));files.Set(true)})
  c.After(6150*time.Millisecond,func(){if len(data.Peek())==100000{data.Set(data.Peek()[90000:])}})'
  EditFixture desktop.go '[]int{50000, 99999, 0}' '[]int{50000, 9999, 0}'
  EditFixture desktop.go 'log.Printf("tab echo=%d/%d", count, n)' 'log.Printf("tab echo=%d/%d",count,n);count=0;for _,t:=range tabs{if strings.Contains(t.Text(),"tick10"){count++}};log.Printf("streams=%d",count)'
  EditFixture desktop.go 'c.After(9*time.Second,' 'duration:=9*time.Second;if *mode=="stable"{duration=67*time.Second};c.After(duration,'
  gofmt -w desktop.go echo.go r1.go
  if($LASTEXITCODE){throw 'format'}
}finally{Pop-Location}
Push-Location "$Out/net"
try{
  Copy-Item "$PSScriptRoot/increment_test.go" .
  EditFixture forward_test.go 'exchange(t, sink, peer)' 'exchange(t, sink, peer)
        if mode=="stop"{exitBarrier(l,target)}'
  gofmt -w forward_test.go increment_test.go
  if($LASTEXITCODE){throw 'format'}
}finally{Pop-Location}
