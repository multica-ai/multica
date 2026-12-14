//go:build handoffprobe
package main
import ("os"; "os/exec"; "path/filepath"; "testing"; "time")
func TestTransientHandoffProbe(t *testing.T) {
 d:=os.Getenv("HANDOFF_RESULTS")
 if d==""{t.Skip("needs a temporary test directory")}
 if os.Getenv("HANDOFF_CHILD")=="1"{time.Sleep(2*time.Second);os.WriteFile(filepath.Join(d,"child"),nil,0600);os.Exit(0)}
 if _,err:=os.Stat(filepath.Join(d,"first"));err==nil{os.WriteFile(filepath.Join(d,"restarted"),nil,0600);os.Exit(0)}
 os.WriteFile(filepath.Join(d,"first"),nil,0600)
 if platformDaemonUsesSystemdHandoff(""){os.Exit(42)}
 c:=exec.Command(os.Args[0],"-test.run=^TestTransientHandoffProbe$")
 c.Env=append(os.Environ(),"HANDOFF_CHILD=1")
 if err:=c.Start();err!=nil{t.Fatal(err)};os.Exit(0)
}
