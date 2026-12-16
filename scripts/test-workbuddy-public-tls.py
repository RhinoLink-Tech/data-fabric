import os, secrets, shutil, subprocess, tempfile, time
from pathlib import Path

suffix=secrets.token_hex(4)
network='df-temporary-public-tls-'+suffix; container='df-temporary-public-tls-postgres-'+suffix
def run(args,**kw): return subprocess.run(args,check=True,**kw)
for typ,name in [('network',network),('container',container)]:
    if subprocess.run(['docker',typ,'inspect',name],stdout=subprocess.DEVNULL,stderr=subprocess.DEVNULL).returncode==0:raise RuntimeError('Test resource name already exists')
with tempfile.TemporaryDirectory(prefix='df-public-tls-') as tmp:
    p=Path(tmp);password=secrets.token_hex(24);(p/'extensions').write_text('subjectAltName=DNS:public-db.example.test\nextendedKeyUsage=serverAuth\n')
    run(['openssl','req','-x509','-newkey','rsa:2048','-nodes','-days','1','-keyout',str(p/'ca.key'),'-out',str(p/'ca.crt'),'-subj','/CN=Data Fabric Test CA'],stdout=subprocess.DEVNULL,stderr=subprocess.DEVNULL)
    run(['openssl','req','-newkey','rsa:2048','-nodes','-keyout',str(p/'server.key'),'-out',str(p/'server.csr'),'-subj','/CN=public-db.example.test'],stdout=subprocess.DEVNULL,stderr=subprocess.DEVNULL)
    run(['openssl','x509','-req','-days','1','-in',str(p/'server.csr'),'-CA',str(p/'ca.crt'),'-CAkey',str(p/'ca.key'),'-CAcreateserial','-extfile',str(p/'extensions'),'-out',str(p/'server.crt')],stdout=subprocess.DEVNULL,stderr=subprocess.DEVNULL)
    envfile=p/'database.env';envfile.write_text('POSTGRES_PASSWORD='+password+'\nPOSTGRES_DB=synthetic\n');os.chmod(envfile,0o600)
    uid=run(['docker','run','--rm','--pull=never','--network','none','--entrypoint','id','postgres:17-alpine@sha256:b0f9560a2de083e2cc7382e75f808c7381a32852a7ec49117deedb300e552b24','-u','postgres'],capture_output=True,text=True).stdout.strip()
    os.chmod(p/'server.key',0o600);os.chmod(p/'server.crt',0o644)
    run(['docker','run','--rm','--pull=never','--network','none','-u','0','-v',str(p)+':/certs','--entrypoint','chown','alpine:3.22',uid+':'+uid,'/certs/server.key'])
    try:
        run(['docker','network','create','--internal','--subnet','11.222.198.0/24',network],stdout=subprocess.DEVNULL)
        run(['docker','run','-d','--pull=never','--name',container,'--network',network,'--ip','11.222.198.10','--env-file',str(envfile),'-v',str(p/'server.crt')+':/tmp/server.crt:ro','-v',str(p/'server.key')+':/tmp/server.key:ro','postgres:17-alpine@sha256:b0f9560a2de083e2cc7382e75f808c7381a32852a7ec49117deedb300e552b24','-c','ssl=on','-c','ssl_cert_file=/tmp/server.crt','-c','ssl_key_file=/tmp/server.key'],stdout=subprocess.DEVNULL)
        cmd=['docker','exec','-i',container,'psql','-U','postgres','-d','synthetic','-v','ON_ERROR_STOP=1']
        for _ in range(60):
            if subprocess.run(cmd,input='SELECT 1;',text=True,stdout=subprocess.DEVNULL,stderr=subprocess.DEVNULL).returncode==0:break
            time.sleep(1)
        else:raise RuntimeError('Synthetic PostgreSQL did not start')
        run(cmd,input='CREATE TABLE customer_orders(id integer primary key); INSERT INTO customer_orders VALUES(1),(2);',text=True,stdout=subprocess.DEVNULL)
        env=os.environ.copy();env.update(GOTOOLCHAIN='local',GOPROXY='off',GOSUMDB='off',DF_PUBLIC_TLS_TEST_IP='11.222.198.10',DF_PUBLIC_TLS_TEST_PASSWORD=password,DF_PUBLIC_TLS_TEST_CA=str(p/'ca.crt'))
        repo=str(Path(__file__).resolve().parent.parent);go=os.environ.get('GO_BINARY') or shutil.which('go')
        if not go:raise RuntimeError('Go executable not found; set GO_BINARY')
        run([go,'test','./internal/workbuddy/onboardinghttp','-run','TestPublicTLSOnboardingRealDatabase','-count=1','-v'],cwd=repo,env=env)
    finally:
        subprocess.run(['docker','rm','-f',container],stdout=subprocess.DEVNULL,stderr=subprocess.DEVNULL)
        subprocess.run(['docker','network','rm',network],stdout=subprocess.DEVNULL,stderr=subprocess.DEVNULL)
