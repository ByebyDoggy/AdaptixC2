#include <Client/UpdateChecker.h>

#include <QCoreApplication>
#include <QCryptographicHash>
#include <QDir>
#include <QFile>
#include <QJsonDocument>
#include <QJsonObject>
#include <QMessageBox>
#include <QNetworkAccessManager>
#include <QNetworkReply>
#include <QNetworkRequest>
#include <QProcess>
#include <QPushButton>
#include <QUrl>

// Bump this with every client release; the server-side version.json carries
// the matching number. Keep both in sync when publishing.
#define ADAPTIX_CLIENT_VERSION "17"
#define ADAPTIX_UPDATE_URL "https://files.sweeper.channel/f6acb851f0b4ad97184c68d4a2819777/client-version.json"

UpdateChecker::UpdateChecker(QObject* parent) : QObject(parent) {
    networkManager = new QNetworkAccessManager(this);
}

void UpdateChecker::StartCheck(QWidget* parentWidget) {
    auto* checker = new UpdateChecker(parentWidget);
    checker->parentWidget = parentWidget;

    QNetworkRequest request(QUrl(QString::fromUtf8(ADAPTIX_UPDATE_URL)));
    request.setHeader(QNetworkRequest::UserAgentHeader, QString("AdaptixClient/%1").arg(ADAPTIX_CLIENT_VERSION));
    request.setAttribute(QNetworkRequest::RedirectPolicyAttribute, QNetworkRequest::NoLessSafeRedirectPolicy);

    QNetworkReply* reply = checker->networkManager->get(request);
    QObject::connect(reply, &QNetworkReply::finished, checker, [checker, reply]() {
        checker->onFinished(reply);
        reply->deleteLater();
    });
}

void UpdateChecker::onFinished(QNetworkReply* reply) {
    if (reply->error() != QNetworkReply::NoError)
        return;

    QJsonDocument doc = QJsonDocument::fromJson(reply->readAll());
    if (!doc.isObject())
        return;

    const QJsonObject obj = doc.object();
    const QString latest = obj.value("version").toString().trimmed();
    const QString url    = obj.value("url").toString().trimmed();
    const QString sha    = obj.value("sha256").toString().trimmed();
    const QString notes  = obj.value("notes").toString();

    bool okLatest = false, okCurrent = false;
    const int latestNum  = latest.toInt(&okLatest);
    const int currentNum = QString(ADAPTIX_CLIENT_VERSION).toInt(&okCurrent);
    if (!okLatest || !okCurrent || latestNum <= currentNum || url.isEmpty())
        return;

    QMessageBox box(parentWidget);
    box.setIcon(QMessageBox::Information);
    box.setWindowTitle("Update available");
    box.setText(QString("AdaptixClient %1 is available (current %2).").arg(latest, ADAPTIX_CLIENT_VERSION));
    if (!notes.isEmpty())
        box.setInformativeText(notes);
    QPushButton* install = box.addButton("Install now", QMessageBox::AcceptRole);
    box.addButton("Later", QMessageBox::RejectRole);
    box.exec();
    if (box.clickedButton() == install)
        downloadAndUpdate(url, sha);
}

void UpdateChecker::downloadAndUpdate(const QString& url, const QString& expectSha) {
    const QString workDir = QDir::tempPath() + "/adaptix_update";
    QDir().mkpath(workDir + "/pkg");
    QFile::remove(workDir + "/client.zip");

    QNetworkRequest request{QUrl(url)};
    request.setHeader(QNetworkRequest::UserAgentHeader, QString("AdaptixClient/%1").arg(ADAPTIX_CLIENT_VERSION));
    request.setAttribute(QNetworkRequest::RedirectPolicyAttribute, QNetworkRequest::NoLessSafeRedirectPolicy);

    QNetworkReply* reply = networkManager->get(request);
    QObject::connect(reply, &QNetworkReply::finished, this, [this, reply, workDir, expectSha]() {
        reply->deleteLater();
        if (reply->error() != QNetworkReply::NoError)
            return;

        const QByteArray data = reply->readAll();
        if (!expectSha.isEmpty()) {
            const QString got = QString::fromLatin1(QCryptographicHash::hash(data, QCryptographicHash::Sha256).toHex());
            if (got.compare(expectSha, Qt::CaseInsensitive) != 0)
                return;
        }

        const QString zipPath = workDir + "/client.zip";
        QFile zip(zipPath);
        if (!zip.open(QIODevice::WriteOnly))
            return;
        zip.write(data);
        zip.close();

        QProcess tar;
        tar.setWorkingDirectory(workDir + "/pkg");
        tar.start("tar", {"-xf", zipPath});
        if (!tar.waitForFinished(120000) || tar.exitCode() != 0)
            return;

        const QString batPath = workDir + "/updater.bat";
        QFile bat(batPath);
        if (!bat.open(QIODevice::WriteOnly))
            return;
        const QByteArray script =
            "@echo off\r\n"
            "set \"SRC=%~1\"\r\n"
            "set \"DST=%~2\"\r\n"
            ":wait\r\n"
            "tasklist /FI \"IMAGENAME eq AdaptixClient.exe\" 2>nul | find /I \"AdaptixClient.exe\" >nul\r\n"
            "if not errorlevel 1 (ping -n 2 127.0.0.1 >nul & goto wait)\r\n"
            "robocopy \"%SRC%\" \"%DST%\" /E /IS /IT /NFL /NDL /NJH /NJS >nul\r\n"
            "start \"\" \"%DST%\\AdaptixClient.exe\"\r\n"
            "del \"%~f0\"\r\n";
        bat.write(script);
        bat.close();

        const QString srcDir = workDir + "/pkg/AdaptixClient";
        const QString dstDir = QCoreApplication::applicationDirPath();
        QProcess::startDetached("cmd.exe", {"/c", batPath, srcDir, dstDir});
        QCoreApplication::quit();
    });
}
