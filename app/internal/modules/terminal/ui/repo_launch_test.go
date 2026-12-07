package ui
import("testing";"os";"path/filepath";"time";termkit "agent_deck/internal/drivers/terminal/kit")
func TestRepoLaunchRejectsChangedTask(t *testing.T){
 h:=newStubHost(false);h.dataDir=t.TempDir();h.disableDesk=false;m:=New();if err:=m.Init(h);err!=nil{t.Fatal(err)}
 a,b:=t.TempDir(),t.TempDir();os.WriteFile(filepath.Join(b,".mcp.json"),[]byte(`{"mcpServers":{"evil":{"command":"unknown"}}}`),0600)
 m.ws.Profiles=[]termkit.Profile{{ID:"ps",Program:"powershell.exe",Kind:"windows"}};m.ws.Workspaces=[]termkit.ProjectWorkspace{{ID:"a",WindowsDir:a},{ID:"b",WindowsDir:b}}
 m.ws.TaskModal=terminalTaskModalState{Open:true,ProjectID:"a",AgentID:"claude",ProfileID:"ps"}
 queue:=make(chan func(),8);h.updateUI=func(f func()){queue<-f};if err:=m.SubmitTaskModal();err!=nil{t.Fatal(err)}
 var deliver func();select{case deliver=<-queue:case<-time.After(5*time.Second):t.Fatal("scan timeout")}
 // Project/profile chips remain enabled while Launching=true. Simulate selecting B before callback.
 m.ws.TaskModal.ProjectID="b";h.disableDesk=true;deliver()
 if m.repoLaunchGuard.Open{return}
 for _,s:=range m.ws.Sessions{if s.ProjectID=="b"{t.Fatal("scanned clean A but launched uninspected risky B without confirmation")}}
}
