TARGET=parseXlsImages

all: mac

linux:
	GOOS=linux GOARCH=amd64 go build -o ./bin/parseXlsImages_${@} .

mac:
	GOOS=darwin GOARCH=amd64 go build -o ./bin/parseXlsImages_${@} .

win:
	GOOS=windows GOARCH=amd64 go build -o ./bin/parseXlsImages.exe .
	GOOS=windows GOARCH=386 go build -o ./bin/parseXlsImages-i386.exe .

clean:
	rm -rf ./bin/*
