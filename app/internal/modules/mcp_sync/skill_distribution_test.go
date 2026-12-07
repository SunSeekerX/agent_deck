package syncmgr
import("testing";"os";"path/filepath";appcfg "agent_deck/internal/core/config";envscan "agent_deck/internal/core/env")
func TestSkillSnapshotResolvesLinkedRoot(t *testing.T){
 root:=t.TempDir();real:=filepath.Join(root,"real");os.MkdirAll(real,0700);content:="Follow precise coding rules.";os.WriteFile(filepath.Join(real,"SKILL.md"),[]byte(content),0600)
 link:=filepath.Join(root,"linked_skill");if err:=os.Symlink(real,link);err!=nil{t.Skipf("directory symlink unavailable: %v",err)}
 sk:=SkillEntry{ID:"linked",Name:"linked_skill",DirPath:link,SkillMDPath:filepath.Join(link,"SKILL.md"),Content:content,ReadOnly:true}
 snap,err:=StageAndScanSkillForDistribution(sk);if err!=nil{t.Fatal(err)};defer snap.Cleanup()
 target:=envscan.Environment{ID:"isolated",Kind:envscan.KindWindows,HomeDir:t.TempDir()};existing:=filepath.Join(target.HomeDir,".claude","skills","linked_skill");os.MkdirAll(existing,0700);os.WriteFile(filepath.Join(existing,"SKILL.md"),[]byte("existing valuable skill"),0600);dst,_,err:=DistributeStagedSkill(snap,"claude",target,false);if err!=nil{t.Fatal(err)}
 got,err:=os.ReadFile(filepath.Join(dst,"SKILL.md"));if err!=nil||string(got)!=content{t.Fatalf("linked source distributed without SKILL.md: err=%v bytes=%d",err,len(got))}
}
func TestSkillSnapshotUsesConfiguredTempDir(t *testing.T){
 prior,_:=appcfg.ActiveLayout();defer appcfg.SetActiveLayout(prior);dataRoot:=t.TempDir();wanted:=filepath.Join(dataRoot,"data","tmp");appcfg.SetActiveLayout(appcfg.DataLayout{Root:dataRoot,TempDir:wanted})
 root:=t.TempDir();os.WriteFile(filepath.Join(root,"SKILL.md"),[]byte("Safe."),0600)
 snap,err:=StageAndScanSkillForDistribution(SkillEntry{ID:"one",Name:"one",DirPath:root,SkillMDPath:filepath.Join(root,"SKILL.md")});if err!=nil{t.Fatal(err)};defer snap.Cleanup()
 if filepath.Clean(filepath.Dir(snap.StageDir))!=filepath.Clean(wanted){t.Fatalf("snapshot escaped configured portable TempDir; actual=%s wanted=%s",filepath.Dir(snap.StageDir),wanted)}
}
